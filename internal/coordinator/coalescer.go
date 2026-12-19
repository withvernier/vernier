package coordinator

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EventPriority defines Chief Coordinator coalescing urgency classes (P0 highest, P3 lowest).
type EventPriority int

const (
	PriorityP0 EventPriority = iota
	PriorityP1
	PriorityP2
	PriorityP3
	DefaultCoalesceWindow = 3000 * time.Millisecond
	DefaultP1Window       = 1000 * time.Millisecond
	DefaultMaxWait        = 15000 * time.Millisecond
	DefaultDedupeCooldown = 30 * time.Second
)

// String returns the canonical P0..P3 label.
func (p EventPriority) String() string {
	if p >= PriorityP0 && p <= PriorityP3 {
		return [...]string{"P0", "P1", "P2", "P3"}[p]
	}
	return "P3"
}

// ClassifyEventPriority maps a Desk event kind to its P0..P3 priority class (ADR-0021).
func ClassifyEventPriority(kind string) EventPriority {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "operator_message", "taint", "breaker_tripped":
		return PriorityP0
	case "critical", "dispatch_stalled", "dispatch_failed":
		return PriorityP1
	case "decision", "intake_ready", "oob_git", "pair_finish", "pair_abort", "friction_reported_high":
		return PriorityP2
	default:
		return PriorityP3
	}
}

// ClassifyEventPriorityWithSeverity maps event kind and optional severity to P0..P3.
func ClassifyEventPriorityWithSeverity(kind, severity string) EventPriority {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "friction_reported" && strings.EqualFold(strings.TrimSpace(severity), "high") {
		return PriorityP2
	}
	return ClassifyEventPriority(k)
}

// IsSelfTriggerEvent reports whether an event originated from Chief Coordinator output.
func IsSelfTriggerEvent(ev CoalescerEvent) bool {
	k := strings.ToLower(strings.TrimSpace(ev.Kind))
	return ev.SelfTriggered || k == "coordinator_turn" || k == "coordinator_card"
}

// CoalescerEvent represents a raw event fed into EventCoalescer from the Desk SSE broker.
type CoalescerEvent struct {
	Kind          string    `json:"kind"`
	EntityKey     string    `json:"entity_key,omitempty"`
	DedupeKey     string    `json:"dedupe_key,omitempty"`
	Rev           int64     `json:"rev"`
	Task          string    `json:"task,omitempty"`
	Letter        int64     `json:"letter,omitempty"`
	Request       int64     `json:"request,omitempty"`
	StateDigest   string    `json:"state_digest,omitempty"`
	Instruction   string    `json:"instruction,omitempty"`
	Severity      string    `json:"severity,omitempty"`
	Private       bool      `json:"-"`
	SelfTriggered bool      `json:"-"`
	ReceivedAt    time.Time `json:"received_at,omitempty"`
}

// CoalescedEvent is a deduplicated entry inside a flushed CoalescedBatch.
type CoalescedEvent struct {
	Kind           string        `json:"kind"`
	EntityKey      string        `json:"entity_key,omitempty"`
	DedupeKey      string        `json:"dedupe_key,omitempty"`
	Priority       EventPriority `json:"priority"`
	Rev            int64         `json:"rev"`
	Task           string        `json:"task,omitempty"`
	Letter         int64         `json:"letter,omitempty"`
	Request        int64         `json:"request,omitempty"`
	Instruction    string        `json:"instruction,omitempty"`
	Severity       string        `json:"severity,omitempty"`
	CollapsedCount int           `json:"collapsed_count"`
	FirstSeenAt    time.Time     `json:"first_seen_at"`
	LastSeenAt     time.Time     `json:"last_seen_at"`
}

// CoalescedBatch is the deterministic event batch handed to Chief Coordinator synthesis.
type CoalescedBatch struct {
	BatchID           string           `json:"batch_id"`
	Priority          EventPriority    `json:"priority"`
	TriggerKinds      []string         `json:"trigger_kinds"`
	TriggerRev        int64            `json:"trigger_rev"`
	StateDigest       string           `json:"state_digest,omitempty"`
	HasOperatorMsg    bool             `json:"has_operator_message"`
	HasUrgentFriction bool             `json:"has_urgent_friction,omitempty"`
	RawEventCount     int              `json:"raw_event_count"`
	Events            []CoalescedEvent `json:"events"`
	FirstEventAt      time.Time        `json:"first_event_at"`
	FlushedAt         time.Time        `json:"flushed_at"`
}

// CoalescerStats exposes live counters for observability and /api/coordinator/chief/status.
type CoalescerStats struct {
	PendingEvents      int            `json:"pending_events"`
	PendingUnique      int            `json:"pending_unique"`
	PendingPriority    string         `json:"pending_priority,omitempty"`
	NextDeadline       *time.Time     `json:"next_deadline,omitempty"`
	BatchesFlushed     int64          `json:"batches_flushed"`
	EventsIngested     int64          `json:"events_ingested"`
	EventsCollapsed    int64          `json:"events_collapsed"`
	DroppedSelfTrigger int64          `json:"dropped_self_trigger"`
	SuppressedQuiet    int64          `json:"suppressed_quiet"`
	SuppressedCooldown int64          `json:"suppressed_cooldown"`
	LastDigest         string         `json:"last_processed_digest,omitempty"`
	Budget             BudgetSnapshot `json:"budget"`
}

// CoalescerConfig configures adaptive debouncing, quiet guard, and Intervention Budget.
type CoalescerConfig struct {
	CoalesceWindow, P1Window, MaxWait, DedupeCooldown, BudgetWindow time.Duration
	InterventionBudgetPct, BudgetMaxSamples                         int
	Now                                                             func() time.Time
	StateDigestFunc                                                 func(ctx context.Context) (string, error)
	OnBatch                                                         func(ctx context.Context, batch CoalescedBatch)
}

type coalesceKey struct{ kind, entityKey string }

// EventCoalescer collapses Desk SSE event bursts into deterministic priority batches
// with adaptive debouncing, state_digest quiet guard, and Intervention Budget tracking.
type EventCoalescer struct {
	cfg                                                     CoalescerConfig
	budget                                                  *InterventionBudget
	seq                                                     atomic.Uint64
	mu                                                      sync.Mutex
	pending                                                 map[coalesceKey]*CoalescedEvent
	dedupeHistory                                           map[string]dedupeRecord
	rawCount                                                int
	batchPriority                                           EventPriority
	hasOperatorMsg, hasUrgentFriction, started              bool
	latestEventDigest, lastProcessedDigest                  string
	batchWindow                                             time.Duration
	firstEventAt, deadline, maxDeadline                     time.Time
	batchesFlushed, eventsIngested, eventsCollapsed         int64
	droppedSelfTrigger, suppressedQuiet, suppressedCooldown int64
	wake, done                                              chan struct{}
	cancel                                                  context.CancelFunc
}

// NewEventCoalescer initializes an EventCoalescer with ADR-0021 defaults and bounds.
func NewEventCoalescer(cfg CoalescerConfig) *EventCoalescer {
	cfg.CoalesceWindow = normalizeCoalesceWindow(cfg.CoalesceWindow)
	cfg.P1Window = max(time.Millisecond, min(DefaultP1Window, cmp.Or(max(time.Duration(0), cfg.P1Window), DefaultP1Window)))
	cfg.MaxWait = cmp.Or(max(time.Duration(0), cfg.MaxWait), DefaultMaxWait)
	cfg.DedupeCooldown = max(time.Duration(0), cfg.DedupeCooldown)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &EventCoalescer{
		cfg: cfg,
		budget: NewInterventionBudget(BudgetConfig{
			BudgetPct: cfg.InterventionBudgetPct, Window: cfg.BudgetWindow,
			MaxSamples: cfg.BudgetMaxSamples, DedupeCooldown: cfg.DedupeCooldown, Now: cfg.Now,
		}),
		pending: make(map[coalesceKey]*CoalescedEvent), batchPriority: PriorityP3,
		dedupeHistory: make(map[string]dedupeRecord), wake: make(chan struct{}, 1),
	}
}

func normalizeCoalesceWindow(window time.Duration) time.Duration {
	return max(500*time.Millisecond, min(60*time.Second, cmp.Or(max(time.Duration(0), window), DefaultCoalesceWindow)))
}

// SetCoalesceWindow applies the saved window to the next batch. A pending batch
// retains its deadlines and can still be expedited by a P0 or P1 event.
func (c *EventCoalescer) SetCoalesceWindow(window time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.CoalesceWindow = normalizeCoalesceWindow(window)
}

// Budget returns the underlying InterventionBudget tracker.
func (c *EventCoalescer) Budget() *InterventionBudget { return c.budget }

// SetLastProcessedDigest seeds the quiet-guard baseline (e.g. from latest completed DB turn).
func (c *EventCoalescer) SetLastProcessedDigest(digest string) {
	c.mu.Lock()
	c.lastProcessedDigest = strings.TrimSpace(digest)
	c.mu.Unlock()
}

// RecordTurnCompleted updates quiet-guard state_digest and records published cards in the budget.
func (c *EventCoalescer) RecordTurnCompleted(inputDigest string, cardDedupeKeys []string) {
	digest := strings.TrimSpace(inputDigest)
	if digest != "" {
		c.SetLastProcessedDigest(digest)
	}
	for _, key := range cardDedupeKeys {
		c.budget.RecordCardPublished(key, digest)
	}
}

// Push ingests one event into the coalescer and reports whether immediate flush (P0) is due.
func (c *EventCoalescer) Push(ev CoalescerEvent) bool {
	if IsSelfTriggerEvent(ev) {
		c.mu.Lock()
		c.droppedSelfTrigger++
		c.mu.Unlock()
		return false
	}
	kind := firstNonEmpty(strings.ToLower(strings.TrimSpace(ev.Kind)), "revision")
	prio, dedupeKey, digest := ClassifyEventPriorityWithSeverity(kind, ev.Severity), strings.TrimSpace(ev.DedupeKey), strings.TrimSpace(ev.StateDigest)
	c.mu.Lock()
	now := cmp.Or(ev.ReceivedAt, c.cfg.Now()).UTC()
	pruneCooldownMap(c.dedupeHistory, now, c.cfg.DedupeCooldown)
	if prio != PriorityP0 && isCooldownActive(c.dedupeHistory, dedupeKey, digest, now, c.cfg.DedupeCooldown) {
		c.suppressedCooldown++
		c.mu.Unlock()
		c.budget.RecordProcessedEventKind(kind, 1)
		return false
	}
	c.mergePendingLocked(ev, kind, prio, dedupeKey, digest, now)
	c.updateScheduleLocked(now, prio)
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return prio == PriorityP0
}

func (c *EventCoalescer) mergePendingLocked(ev CoalescerEvent, kind string, prio EventPriority, dedupeKey, digest string, now time.Time) {
	c.eventsIngested, c.rawCount = c.eventsIngested+1, c.rawCount+1
	c.latestEventDigest, c.hasOperatorMsg = firstNonEmpty(digest, c.latestEventDigest), c.hasOperatorMsg || kind == "operator_message"
	c.hasUrgentFriction = c.hasUrgentFriction || (IsBudgetExemptEventKind(kind) && prio <= PriorityP2)
	entityKey := resolveEntityKey(ev)
	key := coalesceKey{kind: kind, entityKey: entityKey}
	if cur, ok := c.pending[key]; ok {
		c.eventsCollapsed, cur.CollapsedCount, cur.LastSeenAt, cur.Priority = c.eventsCollapsed+1, cur.CollapsedCount+1, now, min(cur.Priority, prio)
		if severityRank(ev.Severity) > severityRank(cur.Severity) {
			cur.Severity = strings.ToLower(strings.TrimSpace(ev.Severity))
		}
		if ev.Rev >= cur.Rev {
			cur.Rev, cur.Letter, cur.Request = ev.Rev, cmp.Or(ev.Letter, cur.Letter), cmp.Or(ev.Request, cur.Request)
			cur.Task, cur.DedupeKey, cur.Instruction = firstNonEmpty(ev.Task, cur.Task), firstNonEmpty(dedupeKey, cur.DedupeKey), firstNonEmpty(ev.Instruction, cur.Instruction)
		}
		return
	}
	c.pending[key] = &CoalescedEvent{
		Kind: kind, EntityKey: entityKey, DedupeKey: dedupeKey, Priority: prio, Rev: ev.Rev,
		Task: ev.Task, Letter: ev.Letter, Request: ev.Request, Instruction: ev.Instruction,
		Severity: strings.ToLower(strings.TrimSpace(ev.Severity)), CollapsedCount: 1, FirstSeenAt: now, LastSeenAt: now,
	}
}

func (c *EventCoalescer) updateScheduleLocked(now time.Time, prio EventPriority) {
	if c.firstEventAt.IsZero() {
		c.batchWindow = c.cfg.CoalesceWindow
		c.firstEventAt, c.maxDeadline, c.batchPriority = now, now.Add(max(c.cfg.MaxWait, c.batchWindow)), prio
		win := [...]time.Duration{0, min(c.cfg.P1Window, c.batchWindow), c.batchWindow, c.batchWindow}[min(PriorityP3, max(PriorityP0, prio))]
		c.deadline = minTime(now.Add(win), c.maxDeadline)
		return
	}
	c.batchPriority = min(c.batchPriority, prio)
	if c.batchPriority == PriorityP0 {
		c.deadline = now
	} else if prio == PriorityP1 {
		c.deadline = minTime(c.deadline, minTime(now.Add(min(c.cfg.P1Window, c.batchWindow)), c.maxDeadline))
	} else if c.batchPriority > PriorityP1 {
		c.deadline = minTime(now.Add(c.batchWindow), c.maxDeadline)
	}
}

// NextDeadline reports the scheduled flush time when events are pending.
func (c *EventCoalescer) NextDeadline() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deadline, len(c.pending) > 0
}

// FlushDue flushes the pending batch if its adaptive deadline has elapsed.
func (c *EventCoalescer) FlushDue(ctx context.Context) (CoalescedBatch, bool) {
	return c.flush(ctx, false)
}

// ForceFlush flushes any pending batch immediately regardless of remaining debounce time.
func (c *EventCoalescer) ForceFlush(ctx context.Context) (CoalescedBatch, bool) {
	return c.flush(ctx, true)
}

func (c *EventCoalescer) flush(ctx context.Context, force bool) (CoalescedBatch, bool) {
	c.mu.Lock()
	now := c.cfg.Now().UTC()
	if len(c.pending) == 0 || (!force && now.Before(c.deadline)) {
		c.mu.Unlock()
		return CoalescedBatch{}, false
	}
	batch := c.drainBatchLocked(now)
	lastDigest, digestFn := c.lastProcessedDigest, c.cfg.StateDigestFunc
	c.mu.Unlock()

	if digestFn != nil {
		if computed, err := digestFn(cmp.Or(ctx, context.Background())); err == nil && strings.TrimSpace(computed) != "" {
			batch.StateDigest = strings.TrimSpace(computed)
		}
	}
	for _, ev := range batch.Events {
		c.budget.RecordProcessedEventKind(ev.Kind, ev.CollapsedCount)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !batch.HasOperatorMsg && !batch.HasUrgentFriction && batch.StateDigest != "" && lastDigest != "" && batch.StateDigest == lastDigest {
		c.suppressedQuiet++
		return CoalescedBatch{}, false
	}
	c.batchesFlushed++
	for _, ev := range batch.Events {
		if c.cfg.DedupeCooldown > 0 && ev.DedupeKey != "" {
			c.dedupeHistory[ev.DedupeKey] = dedupeRecord{lastAt: now, lastDigest: batch.StateDigest}
		}
	}
	return batch, true
}

func (c *EventCoalescer) drainBatchLocked(now time.Time) CoalescedBatch {
	events, kindSet, maxRev := make([]CoalescedEvent, 0, len(c.pending)), make(map[string]struct{}, len(c.pending)), int64(0)
	for _, ev := range c.pending {
		events, kindSet[ev.Kind], maxRev = append(events, *ev), struct{}{}, max(maxRev, ev.Rev)
	}
	slices.SortFunc(events, func(a, b CoalescedEvent) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), a.FirstSeenAt.Compare(b.FirstSeenAt),
			cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.EntityKey, b.EntityKey))
	})
	batch := CoalescedBatch{
		BatchID: fmt.Sprintf("batch-%d-%d", now.UnixMilli(), c.seq.Add(1)), Priority: c.batchPriority,
		TriggerKinds: slices.Sorted(maps.Keys(kindSet)), TriggerRev: maxRev, StateDigest: c.latestEventDigest,
		HasOperatorMsg: c.hasOperatorMsg, HasUrgentFriction: c.hasUrgentFriction, RawEventCount: c.rawCount, Events: events,
		FirstEventAt: c.firstEventAt, FlushedAt: now,
	}
	clear(c.pending)
	c.rawCount, c.batchPriority, c.hasOperatorMsg, c.hasUrgentFriction, c.latestEventDigest = 0, PriorityP3, false, false, ""
	c.firstEventAt, c.deadline, c.maxDeadline = time.Time{}, time.Time{}, time.Time{}
	return batch
}

// Start runs the asynchronous flush loop until Stop or ctx cancellation.
func (c *EventCoalescer) Start(ctx context.Context) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
	c.cancel, c.done, c.started = cancel, make(chan struct{}), true
	c.mu.Unlock()
	go c.loop(runCtx)
}

func (c *EventCoalescer) loop(ctx context.Context) {
	defer close(c.done)
	for {
		deadline, hasPending := c.NextDeadline()
		var timer *time.Timer
		var timerC <-chan time.Time
		if hasPending {
			if wait := deadline.Sub(c.cfg.Now().UTC()); wait <= 0 {
				if batch, ok := c.FlushDue(ctx); ok && c.cfg.OnBatch != nil {
					c.cfg.OnBatch(ctx, batch)
				}
				continue
			} else {
				timer = time.NewTimer(wait)
				timerC = timer.C
			}
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-c.wake:
			if timer != nil {
				timer.Stop()
			}
		case <-timerC:
			if batch, ok := c.FlushDue(ctx); ok && c.cfg.OnBatch != nil {
				c.cfg.OnBatch(ctx, batch)
			}
		}
	}
}

// Stop stops the asynchronous flush loop and waits for clean shutdown.
func (c *EventCoalescer) Stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	cancel, done := c.cancel, c.done
	c.cancel, c.started = nil, false
	c.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// Stats returns a thread-safe snapshot of coalescer and budget metrics.
func (c *EventCoalescer) Stats() CoalescerStats {
	c.mu.Lock()
	stats := CoalescerStats{
		PendingEvents: c.rawCount, PendingUnique: len(c.pending), BatchesFlushed: c.batchesFlushed,
		EventsIngested: c.eventsIngested, EventsCollapsed: c.eventsCollapsed, DroppedSelfTrigger: c.droppedSelfTrigger,
		SuppressedQuiet: c.suppressedQuiet, SuppressedCooldown: c.suppressedCooldown, LastDigest: c.lastProcessedDigest,
	}
	if len(c.pending) > 0 {
		dl := c.deadline
		stats.PendingPriority, stats.NextDeadline = c.batchPriority.String(), &dl
	}
	c.mu.Unlock()
	stats.Budget = c.budget.Snapshot()
	return stats
}

func severityRank(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "high":
		return 3
	case "med":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}
func resolveEntityKey(ev CoalescerEvent) string {
	if v := firstNonEmpty(ev.EntityKey, ev.Task); v != "" {
		return v
	}
	if ev.Request > 0 {
		return fmt.Sprintf("req:%d", ev.Request)
	}
	if ev.Letter > 0 {
		return fmt.Sprintf("letter:%d", ev.Letter)
	}
	return "global"
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
