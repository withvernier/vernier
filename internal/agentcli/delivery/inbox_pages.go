package delivery

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
)

const (
	InboxDecisionLimit = 16
	InboxPageLimit     = 100
	PageTokenPrefix    = "page."
)

var ErrInboxPage = errors.New("токен страницы не соответствует доступному снимку, начните чтение с -page-size")

type inboxPage struct {
	Snapshot    Checkpoint
	Keys        []string
	Size        int
	ClosedTasks []string `json:"closed_tasks,omitempty"`
}

type InboxDecision struct {
	Request  int64  `json:"request"`
	Task     string `json:"task"`
	Decision string `json:"decision"`
	Status   string `json:"status"`
	when     time.Time
}

func checkpointCursor(scope string, cp Checkpoint) string {
	cp.Cursor = ""
	return Fingerprint([]any{scope, cp})
}

func makeInboxCheckpoint(scope string, rev int64, items []Notice) Checkpoint {
	current := Checkpoint{Rev: rev, Items: make(map[string]string, len(items))}
	for _, n := range items {
		current.Items[n.Key] = n.Hash
	}
	current.Cursor = checkpointCursor(scope, current)
	return current
}

func isClosedTaskStatus(v any) bool {
	s, _ := v.(string)
	switch s {
	case "cancelled", "superseded", "evidence_complete", "closed", "done", "merged":
		return true
	default:
		return false
	}
}

func closedTaskKeys(items []Notice, events []inboxEvent) []string {
	state := make(map[string]bool)
	for _, n := range items {
		if n.Item["kind"] == "task" && deskclient.TaskKey.MatchString(n.Key) {
			state[n.Key] = isClosedTaskStatus(n.Item["status"])
		}
	}
	for _, ev := range events {
		if ev.Item["kind"] == "task" && deskclient.TaskKey.MatchString(ev.Key) {
			state[ev.Key] = isClosedTaskStatus(ev.Item["status"])
		}
	}
	var closed []string
	for k, isClosed := range state {
		if isClosed {
			closed = append(closed, k)
		}
	}
	slices.Sort(closed)
	return closed
}

// retainFailedTrackedTasks keeps previously tracked task hashes in the next checkpoint
// when single-task hydration failed transiently, so ack does not drop retry eligibility.
func retainFailedTrackedTasks(current *Checkpoint, p *Position, events []inboxEvent, failed []string) bool {
	if len(failed) == 0 {
		return false
	}
	var latestEventHash map[string]string
	var changed bool
	for _, k := range failed {
		if _, ok := current.Items[k]; ok {
			continue
		}
		if len(events) > 0 && latestEventHash == nil {
			latestEventHash = make(map[string]string, len(events))
			for _, ev := range events {
				latestEventHash[ev.Key] = ev.Hash
			}
		}
		if h, ok := latestEventHash[k]; ok {
			current.Items[k], changed = h, true
			continue
		}
		if h, ok := p.Acked.Items[k]; ok {
			current.Items[k], changed = h, true
			continue
		}
		if h, ok := p.Pending.Items[k]; ok {
			current.Items[k], changed = h, true
		}
	}
	return changed
}

func materializePendingEvents(scope string, rev int64, items []Notice, failed []string) ([]inboxEvent, string, error) {
	current := makeInboxCheckpoint(scope, rev, items)
	var events []inboxEvent
	err := UpdatePosition(scope, func(p *Position) (bool, error) {
		log, exists, dirty, err := openEventLog(scope, p, current.Rev)
		if err != nil {
			return false, err
		}
		added := appendNewEvents(&log, p.Acked.Items, current.Rev, items)
		if added {
			dirty, log.Page = true, nil
		}
		if len(log.Events) == 0 {
			current.Cursor = p.Acked.Cursor
			if dirty && exists {
				if err = saveEventLog(scope, log); err != nil {
					return false, err
				}
			}
			changed := p.Pending.Cursor != "" || len(p.PendingClosed) > 0
			p.Pending, p.PendingClosed = Checkpoint{}, nil
			return changed, nil
		}
		events = make([]inboxEvent, len(log.Events))
		for i, ev := range log.Events {
			ev.Item = maps.Clone(ev.Item)
			events[i] = ev
		}
		lastSeq := log.Events[len(log.Events)-1].Seq
		if !added && !dirty && p.Pending.Cursor != "" && log.PendingCursor == p.Pending.Cursor && log.PendingSeq == lastSeq {
			current.Cursor = p.Pending.Cursor
			return false, nil
		}
		retainFailedTrackedTasks(&current, p, log.Events, failed)
		pending := makeEventCheckpoint(scope, current, log.Events)
		pendingClosed := closedTaskKeys(items, log.Events)
		current.Cursor, log.PendingCursor, log.PendingSeq = pending.Cursor, pending.Cursor, lastSeq
		// Materialize event sequence before advancing the pending cursor in Position.
		if err := saveEventLog(scope, log); err != nil {
			return false, err
		}
		changed := pending.Cursor != p.Pending.Cursor || p.Pending.Rev != pending.Rev ||
			!maps.Equal(p.Pending.Items, pending.Items) || !slices.Equal(p.PendingClosed, pendingClosed)
		p.Pending, p.PendingClosed = pending, pendingClosed
		return changed, nil
	})
	return events, current.Cursor, err
}

func SummarizeInboxWithLog(scope string, rev int64, items []Notice, out object) (object, bool, error) {
	return summarizeInboxWithLog(scope, rev, items, out, nil)
}

func summarizeInboxWithLog(scope string, rev int64, items []Notice, out object, failed []string) (object, bool, error) {
	out["kind"] = "inbox_summary"
	events, cursor, err := materializePendingEvents(scope, rev, items, failed)
	if err != nil {
		return nil, false, err
	}
	counts := map[string]int{}
	var pending int
	decisions := []InboxDecision{}
	for _, ev := range events {
		accumulateSummaryEvent(ev.Item, ev.DecidedAt, counts, &pending, &decisions)
	}
	slices.SortFunc(decisions, func(a, b InboxDecision) int {
		return cmp.Or(b.when.Compare(a.when), cmp.Compare(b.Request, a.Request))
	})
	unread := counts["task"] + counts["review"] + counts["letter"]
	shown := min(len(decisions), InboxDecisionLimit)
	out["cursor"] = cursor
	out["unread"], out["counts"], out["pending"] = unread, counts, pending
	out["decisions"], out["decisions_omitted"] = decisions[:shown], len(decisions)-shown
	return out, unread > 0, nil
}

func accumulateSummaryEvent(item object, decidedAt string, counts map[string]int, pending *int, decisions *[]InboxDecision) {
	kind, _ := item["kind"].(string)
	counts[kind]++
	status, _ := item["status"].(string)
	if status == "pending" {
		*pending++
	}
	decision, _ := item["decision"].(string)
	if kind == "review" && decision != "" {
		request, _ := item["request"].(int64)
		taskKey, _ := item["task"].(string)
		when, _ := time.Parse(time.RFC3339Nano, decidedAt)
		*decisions = append(*decisions, InboxDecision{Request: request, Task: taskKey, Decision: decision, Status: status, when: when})
	}
}

func (p inboxPage) token(scope string, offset int) string {
	digest := Fingerprint([]any{scope, p.Snapshot.Cursor, p.Size, offset, p.Keys})
	return PageTokenPrefix + strconv.Itoa(offset) + "." + digest
}

func (p inboxPage) offset(scope, token string) (int, error) {
	index, _, ok := strings.Cut(strings.TrimPrefix(token, PageTokenPrefix), ".")
	offset, err := strconv.Atoi(index)
	if !ok || err != nil || p.Size < 1 || p.Size > InboxPageLimit || offset < 1 ||
		offset >= len(p.Keys) || offset%p.Size != 0 || token != p.token(scope, offset) {
		return 0, ErrInboxPage
	}
	return offset, nil
}

func createInboxPage(p *Position, current Checkpoint, items []Notice, size int, closed []string) *inboxPage {
	keys := []string{}
	for _, n := range items {
		if p.Acked.Items[n.Key] != n.Hash {
			keys = append(keys, n.Key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	if old := p.Page; old != nil && old.Size == size && old.Snapshot.Rev >= p.Pending.Rev &&
		maps.Equal(old.Snapshot.Items, current.Items) && slices.Equal(old.Keys, keys) &&
		slices.Equal(old.ClosedTasks, closed) {
		return old
	}
	return &inboxPage{Snapshot: current, Keys: keys, Size: size, ClosedTasks: closed}
}

func readInboxPage(scope string, rev int64, items []Notice, sub PageRequest, out object, failed []string) (object, bool, error) {
	out["kind"] = "inbox_page"
	current := makeInboxCheckpoint(scope, rev, items)
	byKey := make(map[string]object, len(items))
	for _, n := range items {
		byKey[n.Key] = n.Item
	}
	changes := []object{}
	err := UpdatePosition(scope, func(p *Position) (bool, error) {
		if current.Rev < p.latestRevision() {
			return false, errInboxOldRevision
		}
		page := p.Page
		offset := 0
		if sub.Token == "" {
			if retainFailedTrackedTasks(&current, p, nil, failed) {
				current.Cursor = checkpointCursor(scope, current)
			}
			page = createInboxPage(p, current, items, sub.Size, closedTaskKeys(items, nil))
		} else {
			if page == nil || page.Snapshot.Rev < p.Pending.Rev {
				return false, ErrInboxPage
			}
			var err error
			offset, err = page.offset(scope, sub.Token)
			if err != nil {
				return false, err
			}
			for _, key := range page.Keys {
				if current.Items[key] != page.Snapshot.Items[key] {
					return false, ErrInboxPage
				}
			}
		}
		pageChanged := page != p.Page
		p.Page = page
		if page == nil {
			out["total"] = 0
			return pageChanged, nil
		}
		out["rev"], out["total"] = page.Snapshot.Rev, len(page.Keys)
		end := min(offset+page.Size, len(page.Keys))
		for _, key := range page.Keys[offset:end] {
			changes = append(changes, byKey[key])
		}
		if end < len(page.Keys) {
			out["next_page"] = page.token(scope, end)
			return pageChanged, nil
		}
		out["cursor"] = page.Snapshot.Cursor
		pendingClosed := slices.Clone(page.ClosedTasks)
		if p.Pending.Cursor == page.Snapshot.Cursor && slices.Equal(p.PendingClosed, pendingClosed) {
			return pageChanged, nil
		}
		p.Pending, p.PendingClosed = page.Snapshot, pendingClosed
		return true, nil
	})
	if err != nil {
		return nil, false, err
	}
	out["changes"] = changes
	return out, len(changes) > 0, nil
}
