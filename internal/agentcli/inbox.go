package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"maps"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/renameio/v2"
)

var (
	validConsumer       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	errInboxOldRevision = errors.New("ревизия проекта старше позиции чтения, проверьте экземпляр CTX и потребителя")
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

func (c client) scope(s state, consumer string) string { return inboxScope(c.projectID(s), consumer) }

func (c client) resolveSubscription(s state, sub subscription) (string, *task, error) {
	if sub.project != "" && s.Project != sub.project {
		return "", nil, errors.New("проект подписки не совпадает с подключённым экземпляром CTX")
	}
	project := c.projectID(s)
	if !sub.scoped() {
		return inboxScope(project, sub.consumer), nil, nil
	}
	t, err := s.lookup(sub.task)
	if err != nil {
		return "", nil, err
	}
	if t.Repo != "" && s.Project != "" && t.Repo != s.Project {
		return "", nil, errors.New("задача относится к другому проекту CTX")
	}
	return watchScope(project, sub.consumer, t.ID, t.key(), sub.run), &t, nil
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
	if strings.HasPrefix(cursor, pageTokenPrefix) {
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
	var acked bool
	err = updatePosition(scope, func(p *position) (bool, error) {
		if cursor == p.Acked.Cursor {
			out["rev"] = p.Acked.Rev
			return false, nil
		}
		if cursor != p.Pending.Cursor {
			return false, errors.New("неизвестный или заменённый курсор, перечитайте inbox")
		}
		// Commit exactly the snapshot delivered, never the state at ack time.
		p.Acked, p.Pending, p.Page = p.Pending, checkpoint{}, nil
		out["rev"], acked = p.Acked.Rev, true
		return true, nil
	})
	if err == nil && acked {
		err = updatePosition(scope, func(p *position) (bool, error) {
			log, exists, loadErr := loadEventLog(scope)
			if loadErr != nil || !exists || !reconcileEventLog(p, &log) {
				return false, loadErr
			}
			return false, saveEventLog(scope, log)
		})
	}
	return out, err
}

func (c client) inbox(s state, consumer string) (object, bool, error) {
	return c.inboxFor(s, subscription{consumer: consumer})
}

func (c client) inboxFor(s state, sub subscription) (object, bool, error) {
	scope, target, err := c.resolveSubscription(s, sub)
	if err != nil {
		return nil, false, err
	}
	var activeRun *binding
	if target != nil && sub.run > 0 {
		status, u := target.runState(sub.run)
		if status != "active" {
			if sub.pageToken != "" {
				return nil, false, errInboxPage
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
				out["counts"], out["decisions"], out["decisions_omitted"] = map[string]int{}, []inboxDecision{}, 0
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
		return summarizeInboxWithLog(scope, s.Data.Rev, items, c.inboxEnvelope(s, sub, target, activeRun))
	}
	if sub.pageSize > 0 || sub.pageToken != "" {
		return readInboxPageWithLog(scope, s.Data.Rev, items, sub, c.inboxEnvelope(s, sub, target, activeRun))
	}
	changes, cursor, err := deliverInboxEvents(scope, s.Data.Rev, items)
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

type inboxEvent struct {
	Seq, Rev             int64
	Key, Hash, DecidedAt string
	Item                 object
}

type inboxEventLog struct {
	NextSeq, AckedSeq, LastRev, PendingSeq int64
	PendingCursor                          string
	Events                                 []inboxEvent
	Page                                   *inboxPage
}

func loadEventLog(scope string) (inboxEventLog, bool, error) {
	path, err := positionPath(scope)
	if err != nil {
		return inboxEventLog{}, false, err
	}
	data, err := os.ReadFile(strings.TrimSuffix(path, ".json") + ".events")
	if errors.Is(err, os.ErrNotExist) {
		return inboxEventLog{NextSeq: 1}, false, nil
	}
	var log inboxEventLog
	if err != nil {
		return log, false, err
	}
	if json.Unmarshal(data, &log) != nil {
		return log, false, errors.New("повреждён журнал событий vrn-agent")
	}
	log.NextSeq = max(log.NextSeq, 1)
	for i := range log.Events {
		for _, f := range []string{"plan", "request", "letter", "parent"} {
			if v, ok := log.Events[i].Item[f].(float64); ok {
				log.Events[i].Item[f] = int64(v)
			}
		}
		log.NextSeq = max(log.NextSeq, log.Events[i].Seq+1)
	}
	return log, true, nil
}

func saveEventLog(scope string, log inboxEventLog) error {
	path, err := positionPath(scope)
	if err != nil {
		return err
	}
	evPath := strings.TrimSuffix(path, ".json") + ".events"
	if len(log.Events) == 0 && log.PendingCursor == "" && log.Page == nil {
		if err = os.Remove(evPath); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := json.Marshal(log)
	if err != nil {
		return err
	}
	return renameio.WriteFile(evPath, append(data, '\n'), 0o600)
}

func reconcileEventLog(p *position, log *inboxEventLog) bool {
	switch {
	case log.AckedSeq > 0 && p.Acked.Rev == 0 && p.Pending.Rev == 0 && p.Page == nil:
		*log = inboxEventLog{NextSeq: 1}
		return true
	case p.Acked.Cursor != "" && log.PendingCursor == p.Acked.Cursor && log.PendingSeq > 0:
		cut := log.PendingSeq
		log.Events = slices.DeleteFunc(log.Events, func(ev inboxEvent) bool { return ev.Seq <= cut })
		log.AckedSeq, log.PendingCursor, log.PendingSeq, log.Page = max(log.AckedSeq, cut), "", 0, nil
		return true
	case p.Acked.Rev > 0 && log.PendingCursor == "" && len(log.Events) > 0:
		n := len(log.Events)
		log.Events = slices.DeleteFunc(log.Events, func(ev inboxEvent) bool { return ev.Rev <= p.Acked.Rev })
		if len(log.Events) != n {
			log.Page = nil
			return true
		}
	}
	return false
}

func openEventLog(scope string, p *position, rev int64) (inboxEventLog, bool, bool, error) {
	log, exists, err := loadEventLog(scope)
	if err != nil {
		return log, false, false, err
	}
	dirty := reconcileEventLog(p, &log)
	if rev < max(p.latestRevision(), log.LastRev) {
		return log, exists, dirty, errInboxOldRevision
	}
	return log, exists, dirty, nil
}

func appendNewEvents(log *inboxEventLog, acked map[string]string, rev int64, items []notice) bool {
	base := make(map[string]string, len(acked)+len(log.Events))
	maps.Copy(base, acked)
	for _, ev := range log.Events {
		base[ev.Key] = ev.Hash
	}
	var added bool
	for _, n := range items {
		if prev, ok := base[n.key]; ok && prev == n.hash {
			continue
		}
		log.Events = append(log.Events, inboxEvent{
			Seq: log.NextSeq, Rev: rev, Key: n.key, Hash: n.hash, DecidedAt: n.decidedAt, Item: maps.Clone(n.item),
		})
		log.NextSeq++
		base[n.key], added = n.hash, true
	}
	if added {
		log.LastRev = max(log.LastRev, rev)
	}
	return added
}

func makeEventCheckpoint(scope string, current checkpoint, events []inboxEvent) checkpoint {
	refs := make([][4]any, len(events))
	for i, ev := range events {
		refs[i] = [4]any{ev.Seq, ev.Rev, ev.Key, ev.Hash}
	}
	cp := checkpoint{Rev: current.Rev, Items: maps.Clone(current.Items)}
	cp.Cursor = fingerprint([]any{scope, cp.Rev, cp.Items, refs})
	return cp
}

func deliverInboxEvents(scope string, rev int64, items []notice) ([]object, string, error) {
	events, cursor, err := materializePendingEvents(scope, rev, items)
	if err != nil {
		return nil, "", err
	}
	changes := make([]object, len(events))
	for i, ev := range events {
		changes[i] = ev.Item
	}
	return changes, cursor, nil
}

func readInboxPageWithLog(scope string, rev int64, items []notice, sub subscription, out object) (object, bool, error) {
	var useLegacy bool
	current, changes := makeInboxCheckpoint(scope, rev, items), []object{}
	err := updatePosition(scope, func(p *position) (bool, error) {
		log, _, dirty, err := openEventLog(scope, p, current.Rev)
		if err != nil {
			return false, err
		}
		if log.Page == nil && (len(log.Events) == 0 || (sub.pageToken != "" && p.Page != nil)) {
			useLegacy = true
			return false, nil
		}
		if sub.pageToken == "" {
			dirty = appendNewEvents(&log, p.Acked.Items, current.Rev, items) || dirty
		}
		keys, byKey := make([]string, len(log.Events)), make(map[string]object, len(log.Events))
		for i, ev := range log.Events {
			k := strconv.FormatInt(ev.Seq, 10)
			keys[i], byKey[k] = k, ev.Item
		}
		pg, offset := log.Page, 0
		if sub.pageToken == "" {
			if pg == nil || pg.Size != sub.pageSize || pg.Snapshot.Rev < p.Pending.Rev || !slices.Equal(pg.Keys, keys) {
				pg = &inboxPage{Snapshot: makeEventCheckpoint(scope, current, log.Events), Keys: keys, Size: sub.pageSize}
				log.Page, dirty = pg, true
			}
		} else if pg == nil || pg.Snapshot.Rev < p.Pending.Rev {
			return false, errInboxPage
		} else if offset, err = pg.offset(scope, sub.pageToken); err != nil {
			return false, err
		}
		for _, k := range pg.Keys {
			if _, ok := byKey[k]; !ok {
				return false, errInboxPage
			}
		}
		out["kind"], out["rev"], out["total"] = "inbox_page", pg.Snapshot.Rev, len(pg.Keys)
		end, posChanged := min(offset+pg.Size, len(pg.Keys)), p.Page != nil
		p.Page = nil
		for _, k := range pg.Keys[offset:end] {
			changes = append(changes, maps.Clone(byKey[k]))
		}
		if end < len(pg.Keys) {
			out["next_page"] = pg.token(scope, end)
			if dirty {
				err = saveEventLog(scope, log)
			}
			return posChanged, err
		}
		lastSeq, _ := strconv.ParseInt(pg.Keys[len(pg.Keys)-1], 10, 64)
		out["cursor"], log.PendingCursor, log.PendingSeq = pg.Snapshot.Cursor, pg.Snapshot.Cursor, lastSeq
		if err = saveEventLog(scope, log); err != nil {
			return false, err
		}
		changed := posChanged || p.Pending.Cursor != pg.Snapshot.Cursor
		p.Pending = pg.Snapshot
		return changed, nil
	})
	if err != nil {
		return nil, false, err
	}
	if useLegacy {
		return readInboxPage(scope, rev, items, sub, out)
	}
	out["changes"] = changes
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
		(seen["page-size"] && (sub.pageSize < 1 || sub.pageSize > inboxPageLimit || seen["page"] || sub.summary)) ||
		(seen["page"] && (sub.pageToken == "" || sub.summary)) {
		return subscription{}, "", 0, errors.New(usage)
	}
	return sub, cursor, limit, nil
}

var (
	watchReconnectInitial = 200 * time.Millisecond
	watchReconnectMax     = time.Second
)

func isWatchRetryableError(err error) bool {
	if err == nil {
		return false
	}
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, errTemporary) || errors.Is(err, errSSEClosed) || isConnectionRefused(err)
}

func nextWatchReconnectDelay(cur time.Duration) time.Duration {
	if cur < watchReconnectInitial {
		return watchReconnectInitial
	}
	return min(cur*2, watchReconnectMax)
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
	const sseUnavailableCooldown, sseReconnectCooldown = 30 * time.Second, 5 * time.Second
	var refresh, sseRetryAt time.Time
	var last int64
	var scope string
	var reconnectDelay time.Duration
	for {
		// A revision is only a wake-up hint. Always read the first snapshot,
		// and periodically recheck the project even on a quiet port.
		var rev int64
		var err error
		if !refresh.IsZero() && time.Now().After(refresh) {
			last = 0
		}
		prevLast, prevOrigin := last, c.origin
		if last > 0 && cmd == "watch" && reconnectDelay == 0 && !time.Now().Before(sseRetryAt) {
			waitCtx, waitCancel := context.WithDeadline(ctx, refresh)
			rev, err = c.waitRevisionEvent(waitCtx, last)
			waitErr := waitCtx.Err()
			waitCancel()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			switch {
			case err == nil:
				reconnectDelay = 0
			case waitErr != nil:
				last, err = 0, nil
			case errors.Is(err, errSSEUnavailable):
				sseRetryAt = time.Now().Add(sseUnavailableCooldown)
				err = c.request(ctx, "GET", "/api/revision", nil, &rev)
			default:
				if c.tryReResolvePort() {
					sseRetryAt = time.Time{}
				} else {
					sseRetryAt = time.Now().Add(sseReconnectCooldown)
				}
				err = c.request(ctx, "GET", "/api/revision", nil, &rev)
			}
		} else if last > 0 {
			err = c.request(ctx, "GET", "/api/revision", nil, &rev)
		}
		if err == nil && (last == 0 || last != rev) {
			var s state
			if s, err = c.read(ctx); err == nil {
				if cmd == "ack" {
					return c.acknowledgeFor(s, sub, cursor)
				}
				nextScope, _, e := c.resolveSubscription(s, sub)
				if e != nil {
					return nil, e
				}
				if scope != "" && scope != nextScope {
					return nil, errors.New("во время ожидания сменился проект CTX")
				}
				scope = nextScope
				out, ready, e := c.inboxFor(s, sub)
				if cmd != "watch" || ready || e != nil {
					return out, e
				}
				last, refresh, reconnectDelay = s.Data.Rev, time.Now().Add(30*time.Second), 0
				if c.origin != prevOrigin {
					sseRetryAt = time.Time{}
				}
				if !time.Now().Before(sseRetryAt) && (prevLast == 0 || last != prevLast || c.origin != prevOrigin) {
					continue
				}
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var sleepFor time.Duration
		if err != nil {
			if cmd != "watch" || !isWatchRetryableError(err) {
				return nil, err
			}
			if c.tryReResolvePort() {
				sseRetryAt = time.Time{}
			}
			reconnectDelay = nextWatchReconnectDelay(reconnectDelay)
			sleepFor = reconnectDelay
		} else {
			rebound := c.origin != prevOrigin
			wasReconnecting := reconnectDelay > 0
			reconnectDelay = 0
			if rebound || wasReconnecting {
				sseRetryAt = time.Time{}
				continue
			}
			sleepFor = time.Second
		}
		if sleepWithContext(ctx, sleepFor) != nil {
			return nil, ctx.Err()
		}
		if cmd == "watch" && reconnectDelay > 0 && c.tryReResolvePort() {
			sseRetryAt = time.Time{}
		}
	}
}
