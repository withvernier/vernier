package delivery

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/google/renameio/v2"

	"vernier/internal/agentcli/deskclient"
)

type object = deskclient.Object
type PageRequest struct {
	Token string
	Size  int
}
type Notice struct {
	Key       string
	Item      object
	Hash      string
	DecidedAt string
}

var errInboxOldRevision = errors.New("ревизия проекта старше позиции чтения, проверьте экземпляр Vernier и потребителя")

func Acknowledge(scope, cursor string, out object) (object, error) {
	var acked bool
	err := UpdatePosition(scope, func(p *Position) (bool, error) {
		if cursor == p.Acked.Cursor {
			out["rev"] = p.Acked.Rev
			return false, nil
		}
		if cursor != p.Pending.Cursor {
			return false, errors.New("неизвестный или заменённый курсор, перечитайте inbox")
		}
		// Commit exactly the snapshot delivered, never the state at ack time.
		p.Acked, p.Pending, p.Page = p.Pending, Checkpoint{}, nil
		if len(p.PendingClosed) > 0 {
			if p.ClosedTasks == nil {
				p.ClosedTasks = make(map[string]bool, len(p.PendingClosed))
			}
			for _, k := range p.PendingClosed {
				p.ClosedTasks[k] = true
			}
			p.PendingClosed = nil
		}
		out["rev"], acked = p.Acked.Rev, true
		return true, nil
	})
	if err == nil && acked {
		err = UpdatePosition(scope, func(p *Position) (bool, error) {
			log, exists, loadErr := loadEventLog(scope)
			if loadErr != nil || !exists || !reconcileEventLog(p, &log) {
				return false, loadErr
			}
			return false, saveEventLog(scope, log)
		})
	}
	return out, err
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
	path, err := PositionPath(scope)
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
	path, err := PositionPath(scope)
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

func reconcileEventLog(p *Position, log *inboxEventLog) bool {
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

func openEventLog(scope string, p *Position, rev int64) (inboxEventLog, bool, bool, error) {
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

func appendNewEvents(log *inboxEventLog, acked map[string]string, rev int64, items []Notice) bool {
	base := make(map[string]string, len(acked)+len(log.Events))
	maps.Copy(base, acked)
	for _, ev := range log.Events {
		base[ev.Key] = ev.Hash
	}
	var added bool
	for _, n := range items {
		if prev, ok := base[n.Key]; ok && prev == n.Hash {
			continue
		}
		log.Events = append(log.Events, inboxEvent{
			Seq: log.NextSeq, Rev: rev, Key: n.Key, Hash: n.Hash, DecidedAt: n.DecidedAt, Item: maps.Clone(n.Item),
		})
		log.NextSeq++
		base[n.Key], added = n.Hash, true
	}
	if added {
		log.LastRev = max(log.LastRev, rev)
	}
	return added
}

func makeEventCheckpoint(scope string, current Checkpoint, events []inboxEvent) Checkpoint {
	refs := make([][4]any, len(events))
	for i, ev := range events {
		refs[i] = [4]any{ev.Seq, ev.Rev, ev.Key, ev.Hash}
	}
	cp := Checkpoint{Rev: current.Rev, Items: maps.Clone(current.Items)}
	cp.Cursor = Fingerprint([]any{scope, cp.Rev, cp.Items, refs})
	return cp
}

func DeliverInboxEvents(scope string, rev int64, items []Notice) ([]object, string, error) {
	return deliverInboxEvents(scope, rev, items, nil)
}

func deliverInboxEvents(scope string, rev int64, items []Notice, failed []string) ([]object, string, error) {
	events, cursor, err := materializePendingEvents(scope, rev, items, failed)
	if err != nil {
		return nil, "", err
	}
	changes := make([]object, len(events))
	for i, ev := range events {
		changes[i] = ev.Item
	}
	return changes, cursor, nil
}

func ReadInboxPageWithLog(scope string, rev int64, items []Notice, sub PageRequest, out object) (object, bool, error) {
	return readInboxPageWithLog(scope, rev, items, sub, out, nil)
}

func readInboxPageWithLog(scope string, rev int64, items []Notice, sub PageRequest, out object, failed []string) (object, bool, error) {
	var useLegacy bool
	current, changes := makeInboxCheckpoint(scope, rev, items), []object{}
	err := UpdatePosition(scope, func(p *Position) (bool, error) {
		log, _, dirty, err := openEventLog(scope, p, current.Rev)
		if err != nil {
			return false, err
		}
		if log.Page == nil && (len(log.Events) == 0 || (sub.Token != "" && p.Page != nil)) {
			useLegacy = true
			return false, nil
		}
		if sub.Token == "" {
			dirty = appendNewEvents(&log, p.Acked.Items, current.Rev, items) || dirty
			retainFailedTrackedTasks(&current, p, log.Events, failed)
		}
		keys, byKey := make([]string, len(log.Events)), make(map[string]object, len(log.Events))
		for i, ev := range log.Events {
			k := strconv.FormatInt(ev.Seq, 10)
			keys[i], byKey[k] = k, ev.Item
		}
		pg, offset := log.Page, 0
		if sub.Token == "" {
			closed := closedTaskKeys(items, log.Events)
			if pg == nil || pg.Size != sub.Size || pg.Snapshot.Rev < p.Pending.Rev ||
				!slices.Equal(pg.Keys, keys) || !slices.Equal(pg.ClosedTasks, closed) {
				pg = &inboxPage{
					Snapshot:    makeEventCheckpoint(scope, current, log.Events),
					Keys:        keys,
					Size:        sub.Size,
					ClosedTasks: closed,
				}
				log.Page, dirty = pg, true
			}
		} else if pg == nil || pg.Snapshot.Rev < p.Pending.Rev {
			return false, ErrInboxPage
		} else if offset, err = pg.offset(scope, sub.Token); err != nil {
			return false, err
		}
		for _, k := range pg.Keys {
			if _, ok := byKey[k]; !ok {
				return false, ErrInboxPage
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
		pendingClosed := slices.Clone(pg.ClosedTasks)
		changed := posChanged || p.Pending.Cursor != pg.Snapshot.Cursor || !slices.Equal(p.PendingClosed, pendingClosed)
		p.Pending, p.PendingClosed = pg.Snapshot, pendingClosed
		return changed, nil
	})
	if err != nil {
		return nil, false, err
	}
	if useLegacy {
		return readInboxPage(scope, rev, items, sub, out, failed)
	}
	out["changes"] = changes
	return out, len(changes) > 0, nil
}
