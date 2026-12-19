package agentcli

import (
	"context"
	"errors"
	"flag"
	"regexp"
	"slices"
	"strings"
	"time"

	"vernier/internal/agentcli/delivery"
)

var (
	validConsumer = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
)

type subscription struct {
	consumer, project, task, pageToken string
	run                                int64
	summary                            bool
	pageSize                           int
}

func (sub subscription) scoped() bool { return sub.task != "" || sub.run > 0 }

func (c client) projectID(s state) string {
	if s.Project != "" {
		return s.Project
	}
	return "demo:" + c.origin
}

func (c client) scope(s state, consumer string) string {
	return delivery.InboxScope(c.projectID(s), consumer)
}

func (c client) resolveSubscription(s state, sub subscription) (string, *task, error) {
	if sub.project != "" && s.Project != sub.project {
		return "", nil, errors.New("проект подписки не совпадает с подключённым экземпляром CTX")
	}
	project := c.projectID(s)
	if !sub.scoped() {
		return delivery.InboxScope(project, sub.consumer), nil, nil
	}
	t, err := s.lookup(sub.task)
	if err != nil {
		return "", nil, err
	}
	if t.Repo != "" && s.Project != "" && t.Repo != s.Project {
		return "", nil, errors.New("задача относится к другому проекту CTX")
	}
	return delivery.WatchScope(project, sub.consumer, t.ID, t.key(), sub.run), &t, nil
}

func (t task) runState(id int64) (string, *binding) {
	for i := range t.Runs {
		u := &t.Runs[i]
		if u.ID != id {
			continue
		}
		if t.Verdict != "approve" || t.Plan < 1 || u.Plan != t.Plan || t.State == "plan_review" || t.State == "plan_return" || t.State == "needs_plan" {
			return "superseded", nil
		}
		if t.State != "results_due" || !slices.ContainsFunc(t.Parts, func(p part) bool { return p.Key == u.Part && p.unfinished() }) {
			return "finished", nil
		}
		return "active", u
	}
	for _, r := range t.History {
		if r.Checkout != nil && r.Checkout.Run == id {
			if t.Plan > 0 && r.Plan != t.Plan {
				return "superseded", nil
			}
			return "finished", nil
		}
	}
	if t.Verdict != "approve" || t.State == "plan_review" || t.State == "plan_return" || t.State == "needs_plan" ||
		slices.ContainsFunc(t.Runs, func(u binding) bool { return u.ID > id }) {
		return "superseded", nil
	}
	if t.State == "merge_due" || t.State == "evidence_complete" || t.State == "checks_due" {
		return "finished", nil
	}
	return "inactive", nil
}

func (c client) acknowledge(s state, consumer, cursor string) (object, error) {
	return c.acknowledgeFor(s, subscription{consumer: consumer}, cursor)
}

func (c client) acknowledgeFor(s state, sub subscription, cursor string) (object, error) {
	if strings.HasPrefix(cursor, delivery.PageTokenPrefix) {
		return nil, errors.New("ack требует курсор подтверждения с последней страницы, а не токен продолжения")
	}
	scope, target, err := c.resolveSubscription(s, sub)
	if err != nil {
		return nil, err
	}
	out := object{"consumer": sub.consumer, "project": s.Project, "cursor": cursor}
	if target != nil {
		out["task"] = target.key()
	}
	if sub.run > 0 {
		out["run"] = sub.run
	}
	return delivery.Acknowledge(scope, cursor, out)
}

func (c client) inbox(s state, consumer string) (object, bool, error) {
	return c.inboxFor(s, subscription{consumer: consumer}, c.scope(s, consumer), nil)
}

func (c client) inboxFor(s state, sub subscription, scope string, target *task) (object, bool, error) {
	var activeRun *binding
	if target != nil && sub.run > 0 {
		status, u := target.runState(sub.run)
		if status != "active" {
			if sub.pageToken != "" {
				return nil, false, delivery.ErrInboxPage
			}
			// An inactive, finished or superseded run never receives continuation changes.
			out := object{
				"project": s.Project, "rev": s.Data.Rev, "consumer": sub.consumer, "task": target.key(),
				"url": c.link("task", target.Number), "run": sub.run, "run_active": false, "run_status": status,
				"cursor": "", "changes": []object{},
			}
			if sub.summary {
				delete(out, "changes")
				out["kind"], out["unread"], out["pending"] = "inbox_summary", 0, 0
				out["counts"], out["decisions"], out["decisions_omitted"] = map[string]int{}, []delivery.InboxDecision{}, 0
			} else if sub.pageSize > 0 {
				delete(out, "cursor")
				out["kind"], out["total"] = "inbox_page", 0
			}
			return out, true, nil
		}
		activeRun = u
	}
	items := c.notices(s)
	if target != nil {
		items = c.taskNotices(s, *target)
	}
	if sub.summary {
		return delivery.SummarizeInboxWithLog(scope, s.Data.Rev, items, c.inboxEnvelope(s, sub, target, activeRun))
	}
	if sub.pageSize > 0 || sub.pageToken != "" {
		return delivery.ReadInboxPageWithLog(scope, s.Data.Rev, items, delivery.PageRequest{Token: sub.pageToken, Size: sub.pageSize}, c.inboxEnvelope(s, sub, target, activeRun))
	}
	changes, cursor, err := delivery.DeliverInboxEvents(scope, s.Data.Rev, items)
	if err != nil {
		return nil, false, err
	}
	out := c.brief(s)
	if target != nil {
		out = c.inboxEnvelope(s, sub, target, activeRun)
	}
	out["changes"], out["consumer"], out["cursor"] = changes, sub.consumer, cursor
	return out, len(changes) > 0, nil
}

func (c client) inboxEnvelope(s state, sub subscription, target *task, run *binding) object {
	out := object{"project": s.Project, "rev": s.Data.Rev, "consumer": sub.consumer}
	if target != nil {
		out["task"], out["url"] = target.key(), c.link("task", target.Number)
	}
	if run != nil {
		out["run"], out["run_active"], out["run_status"] = run.ID, true, "active"
		out["part"], out["plan"] = run.Part, run.Plan
	}
	return out
}

func parseDeliveryFlags(cmd string, args []string) (subscription, string, time.Duration, error) {
	f := flags(cmd)
	var sub subscription
	var cursor string
	var limit time.Duration
	f.StringVar(&sub.consumer, "consumer", "default", "")
	f.StringVar(&sub.project, "project", "", "")
	f.StringVar(&sub.task, "task", "", "")
	f.Int64Var(&sub.run, "run", 0, "")
	switch cmd {
	case "watch":
		f.DurationVar(&limit, "timeout", 0, "")
	case "inbox":
		f.BoolVar(&sub.summary, "summary", false, "")
		f.IntVar(&sub.pageSize, "page-size", 0, "")
		f.StringVar(&sub.pageToken, "page", "", "")
	case "ack":
		f.StringVar(&cursor, "cursor", "", "")
	}
	if f.Parse(args) != nil || f.NArg() != 0 || limit < 0 || !validConsumer.MatchString(sub.consumer) || cmd == "ack" && cursor == "" {
		return subscription{}, "", 0, errors.New(usage)
	}
	seen := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { seen[fl.Name] = true })
	if (seen["project"] && (strings.TrimSpace(sub.project) == "" || strings.TrimSpace(sub.project) != sub.project || strings.ContainsAny(sub.project, "\r\n\x00"))) ||
		(seen["task"] && !taskKey.MatchString(sub.task)) ||
		(seen["run"] && (sub.run < 1 || sub.task == "")) ||
		(seen["page-size"] && (sub.pageSize < 1 || sub.pageSize > delivery.InboxPageLimit || seen["page"] || sub.summary)) ||
		(seen["page"] && (sub.pageToken == "" || sub.summary)) {
		return subscription{}, "", 0, errors.New(usage)
	}
	return sub, cursor, limit, nil
}

func (c client) delivery(ctx context.Context, cmd string, args []string) (object, error) {
	sub, cursor, limit, err := parseDeliveryFlags(cmd, args)
	if err != nil {
		return nil, err
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	updates := revisionWaiter{watch: cmd == "watch"}
	var scope string
	for {
		s, err := updates.next(ctx, &c)
		if err != nil {
			return nil, err
		}
		if cmd == "ack" {
			return c.acknowledgeFor(s, sub, cursor)
		}
		nextScope, target, err := c.resolveSubscription(s, sub)
		if err != nil {
			return nil, err
		}
		if scope != "" && scope != nextScope {
			return nil, errors.New("во время ожидания сменился проект CTX")
		}
		scope = nextScope
		out, ready, err := c.inboxFor(s, sub, scope, target)
		if !updates.watch || ready || err != nil {
			return out, err
		}
	}
}
