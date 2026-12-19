package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
)

const (
	chiefStreamMaxReplayEvents   = 512
	chiefStreamMaxReplayBytes    = 128 * 1024
	chiefStreamFinishedRetention = 60 * time.Second
	chiefStreamKeepaliveInterval = 15 * time.Second
	chiefStreamSubBuffer         = 256
)

// ChiefStreamEvent is a normalized live event sent over /api/coordinator/chief/stream.
type ChiefStreamEvent struct {
	Type         string `json:"type"` // connected, turn_start, step, text_delta, usage, turn_end
	Seq          int64  `json:"seq,omitempty"`
	TurnID       int64  `json:"turn_id,omitempty"`
	SessionID    int64  `json:"session_id,omitempty"`
	ProfileID    string `json:"profile_id,omitempty"`
	Kind         string `json:"kind,omitempty"` // thinking, tool_start, tool_end, progress, cards_generating
	ToolName     string `json:"tool_name,omitempty"`
	Summary      string `json:"summary,omitempty"`
	Delta        string `json:"delta,omitempty"`
	IsError      bool   `json:"is_error,omitempty"`
	InputTokens  int64  `json:"input_tokens,omitempty"`
	OutputTokens int64  `json:"output_tokens,omitempty"`
	Model        string `json:"model,omitempty"`
	Status       string `json:"status,omitempty"`
	TurnSummary  string `json:"turn_summary,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	Timestamp    string `json:"ts,omitempty"`
}

type chiefTurnStreamRecord struct {
	turnID          int64
	sessionID       int64
	profileID       string
	active          bool
	cancel          context.CancelFunc
	finishedAt      time.Time
	seq             int64
	replay          []ChiefStreamEvent
	replayBytes     int
	extractor       *coordinator.ChiefSummaryStreamExtractor
	sawPartialDelta bool
	usageAcc        *coordinator.UsageAccumulator
	lastUsageIn     int64
	lastUsageOut    int64
	lastUsageModel  string
}

type chiefTurnSubscriber struct {
	turnID int64
	ch     chan ChiefStreamEvent
}

type chiefTurnStreamHub struct {
	mu          sync.Mutex
	activeTurn  int64
	turns       map[int64]*chiefTurnStreamRecord
	subscribers map[*chiefTurnSubscriber]struct{}
	nowFunc     func() time.Time
	keepalive   time.Duration
}

func newChiefTurnStreamHub() *chiefTurnStreamHub {
	return &chiefTurnStreamHub{
		turns:       make(map[int64]*chiefTurnStreamRecord),
		subscribers: make(map[*chiefTurnSubscriber]struct{}),
		nowFunc:     time.Now,
		keepalive:   chiefStreamKeepaliveInterval,
	}
}

func (h *chiefTurnStreamHub) now() time.Time {
	if h != nil && h.nowFunc != nil {
		return h.nowFunc()
	}
	return time.Now()
}

func (h *chiefTurnStreamHub) keepaliveInterval() time.Duration {
	if h != nil && h.keepalive > 0 {
		return h.keepalive
	}
	return chiefStreamKeepaliveInterval
}

func (h *chiefTurnStreamHub) pruneExpiredLocked(now time.Time) {
	for id, rec := range h.turns {
		if !rec.active && !rec.finishedAt.IsZero() && now.Sub(rec.finishedAt) > chiefStreamFinishedRetention {
			delete(h.turns, id)
		}
	}
}

func (h *chiefTurnStreamHub) BeginTurn(turnID, sessionID int64, profileID string, cancel context.CancelFunc) {
	if h == nil || turnID <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	h.pruneExpiredLocked(now)
	rec := &chiefTurnStreamRecord{
		turnID:    turnID,
		sessionID: sessionID,
		profileID: strings.TrimSpace(profileID),
		active:    true,
		cancel:    cancel,
		extractor: coordinator.NewChiefSummaryStreamExtractor(),
		usageAcc:  coordinator.NewUsageAccumulator(profileID),
	}
	h.activeTurn = turnID
	h.turns[turnID] = rec
	h.emitLocked(rec, ChiefStreamEvent{
		Type:      "turn_start",
		TurnID:    turnID,
		SessionID: sessionID,
		ProfileID: rec.profileID,
	})
}

func (h *chiefTurnStreamHub) ObserveEvent(turnID int64, ev coordinator.ParsedEvent) {
	if h == nil || turnID <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rec := h.turns[turnID]
	if rec == nil || !rec.active {
		return
	}
	h.observeEventKindLocked(rec, ev)
	h.observeUsageLocked(rec, ev)
}

func (h *chiefTurnStreamHub) observeEventKindLocked(rec *chiefTurnStreamRecord, ev coordinator.ParsedEvent) {
	switch ev.Kind {
	case coordinator.EventDelta:
		if ev.Stream == coordinator.StreamStderr || ev.Delta == "" {
			return
		}
		rec.sawPartialDelta = true
		delta, entering := rec.extractor.Feed(ev.Delta)
		h.emitExtractedLocked(rec, delta, entering)
	case coordinator.EventText:
		if ev.Stream == coordinator.StreamStderr || rec.sawPartialDelta {
			return
		}
		text := ev.Delta
		if text == "" && ev.Summary != "" && ev.Summary != "assistant" {
			text = ev.Summary
		}
		if text == "" {
			return
		}
		delta, entering := rec.extractor.FeedSnapshot(text)
		h.emitExtractedLocked(rec, delta, entering)
	case coordinator.EventThinking:
		summary := strings.TrimSpace(ev.Summary)
		if summary == "" {
			summary = strings.TrimSpace(ev.Delta)
		}
		if summary == "" && ev.Delta == "" {
			return
		}
		h.emitLocked(rec, ChiefStreamEvent{
			Type:    "step",
			Kind:    "thinking",
			Summary: summary,
			Delta:   ev.Delta,
		})
	case coordinator.EventToolStart:
		h.emitLocked(rec, ChiefStreamEvent{
			Type:     "step",
			Kind:     "tool_start",
			ToolName: ev.ToolName,
			Summary:  ev.Summary,
		})
	case coordinator.EventToolEnd:
		h.emitLocked(rec, ChiefStreamEvent{
			Type:     "step",
			Kind:     "tool_end",
			ToolName: ev.ToolName,
			Summary:  ev.Summary,
			IsError:  ev.IsError,
		})
	case coordinator.EventProgress:
		if !isLowSignalProgress(ev.Summary) {
			h.emitLocked(rec, ChiefStreamEvent{
				Type:     "step",
				Kind:     "progress",
				ToolName: ev.ToolName,
				Summary:  strings.TrimSpace(ev.Summary),
			})
		}
	case coordinator.EventError:
		if s := strings.TrimSpace(ev.Summary); s != "" {
			h.emitLocked(rec, ChiefStreamEvent{
				Type:    "step",
				Kind:    "progress",
				Summary: s,
				IsError: true,
			})
		}
	}
}

func (h *chiefTurnStreamHub) emitExtractedLocked(rec *chiefTurnStreamRecord, delta string, enteringCards bool) {
	if delta != "" {
		h.emitLocked(rec, ChiefStreamEvent{
			Type:  "text_delta",
			Delta: delta,
		})
	}
	if enteringCards {
		h.emitLocked(rec, ChiefStreamEvent{
			Type:    "step",
			Kind:    "cards_generating",
			Summary: "Generating action cards...",
		})
	}
}

func (h *chiefTurnStreamHub) observeUsageLocked(rec *chiefTurnStreamRecord, ev coordinator.ParsedEvent) {
	if ev.Usage == nil && strings.TrimSpace(ev.Model) == "" && ev.Kind != coordinator.EventUsage {
		return
	}
	rec.usageAcc.Observe(ev)
	snap := rec.usageAcc.Snapshot()
	if snap.InputTokens == 0 && snap.OutputTokens == 0 {
		return
	}
	if snap.InputTokens == rec.lastUsageIn && snap.OutputTokens == rec.lastUsageOut && snap.Model == rec.lastUsageModel {
		return
	}
	rec.lastUsageIn = snap.InputTokens
	rec.lastUsageOut = snap.OutputTokens
	rec.lastUsageModel = snap.Model
	h.emitLocked(rec, ChiefStreamEvent{
		Type:         "usage",
		InputTokens:  snap.InputTokens,
		OutputTokens: snap.OutputTokens,
		Model:        snap.Model,
	})
}

func (h *chiefTurnStreamHub) FinishTurn(turnID int64, status, turnSummary, errMsg string) {
	if h == nil || turnID <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rec := h.turns[turnID]
	if rec == nil || !rec.active {
		return
	}
	rec.active = false
	rec.cancel = nil
	rec.finishedAt = h.now()
	if h.activeTurn == turnID {
		h.activeTurn = 0
	}
	h.emitLocked(rec, ChiefStreamEvent{
		Type:         "turn_end",
		TurnID:       turnID,
		SessionID:    rec.sessionID,
		ProfileID:    rec.profileID,
		Status:       status,
		TurnSummary:  turnSummary,
		ErrorMessage: errMsg,
	})
}

func (h *chiefTurnStreamHub) CancelTurn(turnID int64) (bool, int64) {
	if h == nil {
		return false, 0
	}
	h.mu.Lock()
	var cancel context.CancelFunc
	var activeID int64
	cancelled := false
	targetID := turnID
	if targetID == 0 {
		targetID = h.activeTurn
	}
	if targetID > 0 {
		if rec := h.turns[targetID]; rec != nil && rec.active && rec.cancel != nil {
			cancel = rec.cancel
			activeID = rec.turnID
			cancelled = true
		} else {
			activeID = h.activeTurn
		}
	} else {
		activeID = h.activeTurn
	}
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return cancelled, activeID
}

func (h *chiefTurnStreamHub) Subscribe(requestedTurnID int64) (int64, []ChiefStreamEvent, <-chan ChiefStreamEvent, func()) {
	h.mu.Lock()
	h.pruneExpiredLocked(h.now())
	activeID := h.activeTurn
	var replay []ChiefStreamEvent
	lookupID := requestedTurnID
	if lookupID == 0 {
		lookupID = activeID
	}
	if lookupID > 0 {
		if rec := h.turns[lookupID]; rec != nil && len(rec.replay) > 0 {
			replay = slices.Clone(rec.replay)
		}
	}
	sub := &chiefTurnSubscriber{
		turnID: requestedTurnID,
		ch:     make(chan ChiefStreamEvent, chiefStreamSubBuffer),
	}
	h.subscribers[sub] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subscribers, sub)
			h.mu.Unlock()
		})
	}
	return activeID, replay, sub.ch, unsub
}

func (h *chiefTurnStreamHub) emitLocked(rec *chiefTurnStreamRecord, ev ChiefStreamEvent) {
	rec.seq++
	ev.Seq = rec.seq
	ev.TurnID = rec.turnID
	if ev.SessionID == 0 {
		ev.SessionID = rec.sessionID
	}
	if ev.Timestamp == "" {
		ev.Timestamp = h.now().UTC().Format(time.RFC3339Nano)
	}
	appendReplayEvent(rec, ev)
	for sub := range h.subscribers {
		if sub.turnID != 0 && sub.turnID != rec.turnID {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			if ev.Type == "turn_end" {
				select {
				case <-sub.ch:
				default:
				}
				select {
				case sub.ch <- ev:
				default:
				}
			}
		}
	}
}

func appendReplayEvent(rec *chiefTurnStreamRecord, ev ChiefStreamEvent) {
	n := len(rec.replay)
	if n > 0 && canCoalesceReplay(rec.replay[n-1], ev) {
		last := &rec.replay[n-1]
		last.Delta += ev.Delta
		if ev.Type == "step" && ev.Kind == "thinking" {
			last.Summary = truncateChiefStreamText(last.Delta, 500)
		}
		last.Seq = ev.Seq
		last.Timestamp = ev.Timestamp
		rec.replayBytes += len(ev.Delta)
	} else {
		rec.replay = append(rec.replay, ev)
		rec.replayBytes += estimateChiefStreamEventBytes(ev)
	}
	trimReplayBuffer(rec)
}

func canCoalesceReplay(prev, next ChiefStreamEvent) bool {
	if prev.Type == "text_delta" && next.Type == "text_delta" {
		return true
	}
	return prev.Type == "step" && next.Type == "step" && prev.Kind == "thinking" && next.Kind == "thinking"
}

func trimReplayBuffer(rec *chiefTurnStreamRecord) {
	for len(rec.replay) > 1 && (len(rec.replay) > chiefStreamMaxReplayEvents || rec.replayBytes > chiefStreamMaxReplayBytes) {
		evictIdx := 0
		if len(rec.replay) > 2 && rec.replay[0].Type == "turn_start" {
			evictIdx = 1
		}
		rec.replayBytes -= estimateChiefStreamEventBytes(rec.replay[evictIdx])
		rec.replay = append(rec.replay[:evictIdx], rec.replay[evictIdx+1:]...)
	}
	if rec.replayBytes < 0 {
		rec.replayBytes = 0
	}
}

func estimateChiefStreamEventBytes(ev ChiefStreamEvent) int {
	return 96 + len(ev.Type) + len(ev.ProfileID) + len(ev.Kind) + len(ev.ToolName) +
		len(ev.Summary) + len(ev.Delta) + len(ev.Model) + len(ev.Status) +
		len(ev.TurnSummary) + len(ev.ErrorMessage) + len(ev.Timestamp)
}

func truncateChiefStreamText(s string, maxRunes int) string {
	trimmed := strings.TrimSpace(s)
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}
	return string(runes[:maxRunes]) + "..."
}

func isLowSignalProgress(summary string) bool {
	switch strings.ToLower(strings.TrimSpace(summary)) {
	case "", "ping", "stream_event", "message_start", "message_delta", "message_stop", "content_block_start", "content_block_stop":
		return true
	default:
		return false
	}
}

func writeChiefSSEEvent(w http.ResponseWriter, flusher http.Flusher, ev ChiefStreamEvent) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, payload); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func (a *App) handleCoordinatorChiefStream(w http.ResponseWriter, r *http.Request) {
	if !principalFromContext(r.Context()).IsOperator() {
		writeSecurityError(w, r, http.StatusForbidden, coordinatorOperatorOnlyMsg)
		return
	}
	var requestedTurnID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("turn_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 0 {
			writeSecurityError(w, r, http.StatusBadRequest, "invalid turn_id")
			return
		}
		requestedTurnID = id
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeSecurityError(w, r, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	rc := http.NewResponseController(w)
	logNonFatalErr("chief.stream.clear_write_deadline", rc.SetWriteDeadline(time.Time{}), http.ErrNotSupported)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	hub := a.chiefEngine().streamHub()
	activeTurnID, replay, ch, unsub := hub.Subscribe(requestedTurnID)
	defer unsub()

	connected := ChiefStreamEvent{
		Type:      "connected",
		TurnID:    activeTurnID,
		Timestamp: hub.now().UTC().Format(time.RFC3339Nano),
	}
	if err := writeChiefSSEEvent(w, flusher, connected); err != nil {
		return
	}
	for _, ev := range replay {
		if err := writeChiefSSEEvent(w, flusher, ev); err != nil {
			return
		}
	}
	ticker := time.NewTicker(hub.keepaliveInterval())
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeChiefSSEEvent(w, flusher, ev); err != nil {
				return
			}
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
