package agentcli

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	inboxDecisionLimit = 16
	inboxPageLimit     = 100
	pageTokenPrefix    = "page."
)

var errInboxPage = errors.New("токен страницы не соответствует доступному снимку, начните чтение с -page-size")

type inboxPage struct {
	Snapshot checkpoint
	Keys     []string
	Size     int
}

type inboxDecision struct {
	Request  int64  `json:"request"`
	Task     string `json:"task"`
	Decision string `json:"decision"`
	Status   string `json:"status"`
	when     time.Time
}

func makeInboxCheckpoint(scope string, rev int64, items []notice) checkpoint {
	current := checkpoint{Rev: rev, Items: make(map[string]string, len(items))}
	for _, n := range items {
		current.Items[n.key] = n.hash
	}
	current.Cursor = fingerprint([]any{scope, current})
	return current
}

func materializePendingEvents(scope string, rev int64, items []notice) ([]inboxEvent, string, error) {
	current := makeInboxCheckpoint(scope, rev, items)
	var events []inboxEvent
	err := updatePosition(scope, func(p *position) (bool, error) {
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
			changed := p.Pending.Cursor != ""
			p.Pending = checkpoint{}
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
		pending := makeEventCheckpoint(scope, current, log.Events)
		current.Cursor, log.PendingCursor, log.PendingSeq = pending.Cursor, pending.Cursor, lastSeq
		// Materialize event sequence before advancing the pending cursor in position.
		if err := saveEventLog(scope, log); err != nil {
			return false, err
		}
		changed := pending.Cursor != p.Pending.Cursor || p.Pending.Rev != pending.Rev || !maps.Equal(p.Pending.Items, pending.Items)
		p.Pending = pending
		return changed, nil
	})
	return events, current.Cursor, err
}

func summarizeInboxWithLog(scope string, rev int64, items []notice, out object) (object, bool, error) {
	out["kind"] = "inbox_summary"
	events, cursor, err := materializePendingEvents(scope, rev, items)
	if err != nil {
		return nil, false, err
	}
	counts := map[string]int{}
	var pending int
	decisions := []inboxDecision{}
	for _, ev := range events {
		accumulateSummaryEvent(ev.Item, ev.DecidedAt, counts, &pending, &decisions)
	}
	slices.SortFunc(decisions, func(a, b inboxDecision) int {
		return cmp.Or(b.when.Compare(a.when), cmp.Compare(b.Request, a.Request))
	})
	unread := counts["task"] + counts["review"] + counts["letter"]
	shown := min(len(decisions), inboxDecisionLimit)
	out["cursor"] = cursor
	out["unread"], out["counts"], out["pending"] = unread, counts, pending
	out["decisions"], out["decisions_omitted"] = decisions[:shown], len(decisions)-shown
	return out, unread > 0, nil
}

func accumulateSummaryEvent(item object, decidedAt string, counts map[string]int, pending *int, decisions *[]inboxDecision) {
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
		*decisions = append(*decisions, inboxDecision{Request: request, Task: taskKey, Decision: decision, Status: status, when: when})
	}
}

func (p inboxPage) token(scope string, offset int) string {
	digest := fingerprint([]any{scope, p.Snapshot.Cursor, p.Size, offset, p.Keys})
	return pageTokenPrefix + strconv.Itoa(offset) + "." + digest
}

func (p inboxPage) offset(scope, token string) (int, error) {
	index, _, ok := strings.Cut(strings.TrimPrefix(token, pageTokenPrefix), ".")
	offset, err := strconv.Atoi(index)
	if !ok || err != nil || p.Size < 1 || p.Size > inboxPageLimit || offset < 1 ||
		offset >= len(p.Keys) || offset%p.Size != 0 || token != p.token(scope, offset) {
		return 0, errInboxPage
	}
	return offset, nil
}

func createInboxPage(p *position, current checkpoint, items []notice, size int) *inboxPage {
	keys := []string{}
	for _, n := range items {
		if p.Acked.Items[n.key] != n.hash {
			keys = append(keys, n.key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	if old := p.Page; old != nil && old.Size == size && old.Snapshot.Rev >= p.Pending.Rev &&
		maps.Equal(old.Snapshot.Items, current.Items) && slices.Equal(old.Keys, keys) {
		return old
	}
	return &inboxPage{Snapshot: current, Keys: keys, Size: size}
}

func readInboxPage(scope string, rev int64, items []notice, sub subscription, out object) (object, bool, error) {
	out["kind"] = "inbox_page"
	current := makeInboxCheckpoint(scope, rev, items)
	byKey := make(map[string]object, len(items))
	for _, n := range items {
		byKey[n.key] = n.item
	}
	changes := []object{}
	err := updatePosition(scope, func(p *position) (bool, error) {
		if current.Rev < p.latestRevision() {
			return false, errInboxOldRevision
		}
		page := p.Page
		offset := 0
		if sub.pageToken == "" {
			page = createInboxPage(p, current, items, sub.pageSize)
		} else {
			if page == nil || page.Snapshot.Rev < p.Pending.Rev {
				return false, errInboxPage
			}
			var err error
			offset, err = page.offset(scope, sub.pageToken)
			if err != nil {
				return false, err
			}
			for _, key := range page.Keys {
				if current.Items[key] != page.Snapshot.Items[key] {
					return false, errInboxPage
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
		if p.Pending.Cursor == page.Snapshot.Cursor {
			return pageChanged, nil
		}
		p.Pending = page.Snapshot
		return true, nil
	})
	if err != nil {
		return nil, false, err
	}
	out["changes"] = changes
	return out, len(changes) > 0, nil
}
