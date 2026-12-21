package delivery

import (
	"context"
	"errors"
	"flag"
	"regexp"
	"slices"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
)

var ValidConsumer = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

type Subscription struct {
	Consumer  string
	Project   string
	Task      string
	PageToken string
	Run       int64
	Summary   bool
	PageSize  int
}

func (sub Subscription) Scoped() bool { return sub.Task != "" || sub.Run > 0 }

func ProjectID(c deskclient.Client, s deskclient.State) string {
	if s.Project != "" {
		return s.Project
	}
	return "demo:" + c.Origin
}

func Scope(c deskclient.Client, s deskclient.State, consumer string) string {
	return InboxScope(ProjectID(c, s), consumer)
}

func ResolveSubscription(c deskclient.Client, s deskclient.State, sub Subscription) (string, *deskclient.Task, error) {
	if sub.Project != "" && s.Project != sub.Project {
		return "", nil, errors.New("проект подписки не совпадает с подключённым экземпляром Vernier")
	}
	project := ProjectID(c, s)
	if !sub.Scoped() {
		return InboxScope(project, sub.Consumer), nil, nil
	}
	t, err := s.Lookup(sub.Task)
	if err != nil {
		return "", nil, err
	}
	if t.Repo != "" && s.Project != "" && t.Repo != s.Project {
		return "", nil, errors.New("задача относится к другому проекту Vernier")
	}
	return WatchScope(project, sub.Consumer, t.ID, t.Key(), sub.Run), &t, nil
}

func RunState(t deskclient.Task, id int64) (string, *deskclient.Binding) {
	for i := range t.Runs {
		u := &t.Runs[i]
		if u.ID != id {
			continue
		}
		if t.Verdict != "approve" || t.Plan < 1 || u.Plan != t.Plan || t.State == "plan_review" || t.State == "plan_return" || t.State == "needs_plan" {
			return "superseded", nil
		}
		if t.State != "results_due" || !slices.ContainsFunc(t.Parts, func(p deskclient.Part) bool { return p.Key == u.Part && p.Unfinished() }) {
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
		slices.ContainsFunc(t.Runs, func(u deskclient.Binding) bool { return u.ID > id }) {
		return "superseded", nil
	}
	if t.State == "merge_due" || t.State == "evidence_complete" || t.State == "checks_due" {
		return "finished", nil
	}
	return "inactive", nil
}

func AcknowledgeClient(c deskclient.Client, s deskclient.State, consumer, cursor string) (deskclient.Object, error) {
	return AcknowledgeFor(c, s, Subscription{Consumer: consumer}, cursor)
}

func AcknowledgeFor(c deskclient.Client, s deskclient.State, sub Subscription, cursor string) (deskclient.Object, error) {
	if strings.HasPrefix(cursor, PageTokenPrefix) {
		return nil, errors.New("ack требует курсор подтверждения с последней страницы, а не токен продолжения")
	}
	scope, target, err := ResolveSubscription(c, s, sub)
	if err != nil {
		return nil, err
	}
	out := deskclient.Object{"consumer": sub.Consumer, "project": s.Project, "cursor": cursor}
	if target != nil {
		out["task"] = target.Key()
	}
	if sub.Run > 0 {
		out["run"] = sub.Run
	}
	return Acknowledge(scope, cursor, out)
}

func Inbox(c deskclient.Client, s deskclient.State, consumer string, briefFn func(deskclient.State) deskclient.Object) (deskclient.Object, bool, error) {
	return InboxFor(c, s, Subscription{Consumer: consumer}, Scope(c, s, consumer), nil, briefFn)
}

func InboxFor(c deskclient.Client, s deskclient.State, sub Subscription, scope string, target *deskclient.Task, briefFn func(deskclient.State) deskclient.Object) (deskclient.Object, bool, error) {
	return inboxForWithFailed(c, s, sub, scope, target, briefFn, nil)
}

func inboxForWithFailed(c deskclient.Client, s deskclient.State, sub Subscription, scope string, target *deskclient.Task, briefFn func(deskclient.State) deskclient.Object, failed []string) (deskclient.Object, bool, error) {
	var activeRun *deskclient.Binding
	if target != nil && sub.Run > 0 {
		status, u := RunState(*target, sub.Run)
		if status != "active" {
			if sub.PageToken != "" {
				return nil, false, ErrInboxPage
			}
			out := deskclient.Object{
				"project": s.Project, "rev": s.Data.Rev, "consumer": sub.Consumer, "task": target.Key(),
				"url": c.Link("task", target.Number), "run": sub.Run, "run_active": false, "run_status": status,
				"cursor": "", "changes": []deskclient.Object{},
			}
			if sub.Summary {
				delete(out, "changes")
				out["kind"], out["unread"], out["pending"] = "inbox_summary", 0, 0
				out["counts"], out["decisions"], out["decisions_omitted"] = map[string]int{}, []InboxDecision{}, 0
			} else if sub.PageSize > 0 {
				delete(out, "cursor")
				out["kind"], out["total"] = "inbox_page", 0
			}
			return out, true, nil
		}
		activeRun = u
	}
	items := Notices(c, s)
	if target != nil {
		items = TaskNotices(c, s, *target)
	}
	if sub.Summary {
		return summarizeInboxWithLog(scope, s.Data.Rev, items, InboxEnvelope(c, s, sub, target, activeRun), failed)
	}
	if sub.PageSize > 0 || sub.PageToken != "" {
		return readInboxPageWithLog(scope, s.Data.Rev, items, PageRequest{Token: sub.PageToken, Size: sub.PageSize}, InboxEnvelope(c, s, sub, target, activeRun), failed)
	}
	changes, cursor, err := deliverInboxEvents(scope, s.Data.Rev, items, failed)
	if err != nil {
		return nil, false, err
	}
	var out deskclient.Object
	if target != nil || briefFn == nil {
		out = InboxEnvelope(c, s, sub, target, activeRun)
	} else {
		out = briefFn(s)
	}
	out["changes"], out["consumer"], out["cursor"] = changes, sub.Consumer, cursor
	return out, len(changes) > 0, nil
}

func InboxEnvelope(c deskclient.Client, s deskclient.State, sub Subscription, target *deskclient.Task, run *deskclient.Binding) deskclient.Object {
	out := deskclient.Object{"project": s.Project, "rev": s.Data.Rev, "consumer": sub.Consumer}
	if target != nil {
		out["task"], out["url"] = target.Key(), c.Link("task", target.Number)
	}
	if run != nil {
		out["run"], out["run_active"], out["run_status"] = run.ID, true, "active"
		out["part"], out["plan"] = run.Part, run.Plan
	}
	return out
}

type DeliverOptions struct {
	Sub         Subscription
	Cursor      string
	Limit       time.Duration
	HasProject  bool
	HasTask     bool
	HasRun      bool
	HasPageSize bool
	HasPage     bool
}

func ValidateDeliveryOptions(cmd string, opts DeliverOptions) error {
	sub := opts.Sub
	if opts.Limit < 0 || !ValidConsumer.MatchString(sub.Consumer) || (cmd == "ack" && opts.Cursor == "") {
		return errors.New(deskclient.UsageText)
	}
	if (opts.HasProject && (strings.TrimSpace(sub.Project) == "" || strings.TrimSpace(sub.Project) != sub.Project || strings.ContainsAny(sub.Project, "\r\n\x00"))) ||
		(opts.HasTask && !deskclient.TaskKey.MatchString(sub.Task)) ||
		(opts.HasRun && (sub.Run < 1 || sub.Task == "")) ||
		(opts.HasPageSize && (sub.PageSize < 1 || sub.PageSize > InboxPageLimit || opts.HasPage || sub.Summary)) ||
		(opts.HasPage && (sub.PageToken == "" || sub.Summary)) {
		return errors.New(deskclient.UsageText)
	}
	return nil
}

func ParseDeliveryFlags(cmd string, args []string) (Subscription, string, time.Duration, error) {
	f := deskclient.Flags(cmd)
	var opts DeliverOptions
	f.StringVar(&opts.Sub.Consumer, "consumer", "default", "")
	f.StringVar(&opts.Sub.Project, "project", "", "")
	f.StringVar(&opts.Sub.Task, "task", "", "")
	f.Int64Var(&opts.Sub.Run, "run", 0, "")
	switch cmd {
	case "watch":
		f.DurationVar(&opts.Limit, "timeout", 0, "")
	case "inbox":
		f.BoolVar(&opts.Sub.Summary, "summary", false, "")
		f.IntVar(&opts.Sub.PageSize, "page-size", 0, "")
		f.StringVar(&opts.Sub.PageToken, "page", "", "")
	case "ack":
		f.StringVar(&opts.Cursor, "cursor", "", "")
	}
	if f.Parse(args) != nil || f.NArg() != 0 {
		return Subscription{}, "", 0, errors.New(deskclient.UsageText)
	}
	f.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "project":
			opts.HasProject = true
		case "task":
			opts.HasTask = true
		case "run":
			opts.HasRun = true
		case "page-size":
			opts.HasPageSize = true
		case "page":
			opts.HasPage = true
		}
	})
	if err := ValidateDeliveryOptions(cmd, opts); err != nil {
		return Subscription{}, "", 0, err
	}
	return opts.Sub, opts.Cursor, opts.Limit, nil
}

func Deliver(ctx context.Context, c *deskclient.Client, cmd string, args []string, briefFn func(deskclient.State) deskclient.Object) (deskclient.Object, error) {
	sub, cursor, limit, err := ParseDeliveryFlags(cmd, args)
	if err != nil {
		return nil, err
	}
	return DeliverWithOptions(ctx, c, cmd, DeliverOptions{Sub: sub, Cursor: cursor, Limit: limit}, briefFn)
}

func DeliverWithOptions(ctx context.Context, c *deskclient.Client, cmd string, opts DeliverOptions, briefFn func(deskclient.State) deskclient.Object) (deskclient.Object, error) {
	if err := ValidateDeliveryOptions(cmd, opts); err != nil {
		return nil, err
	}
	if opts.Limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Limit)
		defer cancel()
	}
	updates := deskclient.RevisionWaiter{Watch: cmd == "watch"}
	var scope string
	for {
		s, err := updates.Next(ctx, c)
		if err != nil {
			return nil, err
		}
		if cmd == "ack" {
			if opts.Sub.Task != "" {
				if _, lerr := s.Lookup(opts.Sub.Task); lerr != nil {
					if hydrated, _, herr := c.HydrateTaskFromSummary(ctx, s, opts.Sub.Task, false); herr == nil {
						s = hydrated
					}
				}
			}
			return AcknowledgeFor(*c, s, opts.Sub, opts.Cursor)
		}
		if opts.Sub.Task != "" {
			if _, lerr := s.Lookup(opts.Sub.Task); lerr != nil {
				if hydrated, _, herr := c.HydrateTaskFromSummary(ctx, s, opts.Sub.Task, false); herr == nil {
					s = hydrated
				}
			}
		}
		nextScope, target, err := ResolveSubscription(*c, s, opts.Sub)
		if err != nil {
			return nil, err
		}
		if scope != "" && scope != nextScope {
			return nil, errors.New("во время ожидания сменился проект Vernier")
		}
		scope = nextScope
		var failedTracked []string
		if target == nil && s.DetailSupported {
			failedTracked = hydrateClosedTrackedTasks(ctx, c, &s, scope)
		}
		out, ready, err := inboxForWithFailed(*c, s, opts.Sub, scope, target, briefFn, failedTracked)
		if !updates.Watch || ready || err != nil {
			return out, err
		}
	}
}

// Keep cursor.go helper referenced while PendingClosed is updated atomically with Pending.
var _ = markPendingClosedTasks

func hydrateClosedTrackedTasks(ctx context.Context, c *deskclient.Client, s *deskclient.State, scope string) []string {
	pos := readPositionSnapshot(scope)
	present := make(map[string]bool, len(s.Data.Tasks))
	for _, t := range s.Data.Tasks {
		present[t.Key()] = true
	}
	candidates := make(map[string]bool)
	for k := range pos.Acked.Items {
		if deskclient.TaskKey.MatchString(k) && !present[k] && !pos.ClosedTasks[k] {
			candidates[k] = true
		}
	}
	for k := range pos.Pending.Items {
		if deskclient.TaskKey.MatchString(k) && !present[k] && !pos.ClosedTasks[k] {
			candidates[k] = true
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	var failed []string
	var hydratedAny bool
	for key := range candidates {
		detail, err := c.FetchTaskDetail(ctx, key)
		if err != nil {
			if !errors.Is(err, deskclient.ErrDetailNotFound) {
				failed = append(failed, key)
			}
			continue
		}
		if detail.Rev > s.Data.Rev {
			s.Data.Rev = detail.Rev
		}
		deskclient.ReplaceOrAppendTask(s, detail.Task)
		hydratedAny = true
	}
	if hydratedAny {
		s.FilterCriticalLinks()
	}
	slices.Sort(failed)
	return failed
}
