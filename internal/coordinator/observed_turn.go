package coordinator

import (
	"encoding/json"
	"strings"
	"sync"
)

// ObservedTurnCounter counts explicit provider turn completions for one dispatch.
// It receives events from every process segment, including after compaction.
type ObservedTurnCounter struct {
	mu       sync.Mutex
	observed bool
	count    int
	threadID string
	startID  string
	closed   bool
	seen     map[observedTurnID]struct{}
}

type observedTurnID struct {
	thread, turn string
}

// NewObservedTurnCounter enables counting for streams with explicit turn markers.
func NewObservedTurnCounter(profile RunnerProfile) *ObservedTurnCounter {
	if isACPProfile(profile) {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(profile.Parser)) {
	case ParserCodexJSONL, "codex":
		return &ObservedTurnCounter{seen: make(map[observedTurnID]struct{})}
	default:
		return nil
	}
}

// Observe accepts structured stdout lifecycle events. Session and thread
// summaries can also set Done, so the provider's raw event type is required.
func (c *ObservedTurnCounter) Observe(ev ParsedEvent) {
	if c == nil || ev.Stream != StreamStdout {
		return
	}
	if ev.Kind != EventResult && ev.Kind != EventError && ev.Summary != "thread.started" && ev.Summary != "turn.started" {
		return
	}
	var marker struct {
		Type   string `json:"type"`
		TurnID string `json:"turn_id"`
		ID     string `json:"id"`
	}
	if err := json.Unmarshal([]byte(ev.RawLine), &marker); err != nil {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(marker.Type))
	switch kind {
	case "thread.started", "turn.started", "turn.failed":
	case "turn.completed":
		if ev.Kind != EventResult || !ev.Done || ev.IsError {
			return
		}
	default:
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.observed = true
	threadID := firstNonEmpty(ev.SessionID, c.threadID)
	if c.threadID != "" && threadID != c.threadID {
		c.startID, c.closed = "", false
	}
	c.threadID = threadID
	id := firstNonEmpty(marker.TurnID, marker.ID)
	switch kind {
	case "turn.started":
		c.startID, c.closed = id, false
	case "turn.failed":
		c.closed = true
	case "turn.completed":
		c.completeTurn(firstNonEmpty(id, c.startID))
	}
}

func (c *ObservedTurnCounter) completeTurn(id string) {
	if id == "" {
		// Codex can omit turn IDs. Lifecycle boundaries separate anonymous turns.
		if c.closed {
			return
		}
	} else {
		key := observedTurnID{thread: c.threadID, turn: id}
		if _, seen := c.seen[key]; seen {
			c.closed = true
			return
		}
		c.seen[key] = struct{}{}
	}
	c.closed = true
	c.count++
}

// Snapshot returns nil until the stream provides turn evidence. A recognized
// lifecycle without any completions returns a pointer to zero.
func (c *ObservedTurnCounter) Snapshot() *int {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.observed {
		return nil
	}
	return new(c.count)
}
