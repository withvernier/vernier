package coordinator

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// BudgetAction describes the Intervention Budget gate outcome for a candidate Action Card.
type BudgetAction string

const (
	DefaultInterventionBudgetPct              = 15
	RiskLow                                   = "low"
	RiskMedium                                = "medium"
	RiskHigh                                  = "high"
	BudgetActionAllow            BudgetAction = "allow"
	BudgetActionDeferDigest      BudgetAction = "defer_digest"
	BudgetActionSuppressCooldown BudgetAction = "suppress_cooldown"
)

// CardCandidate summarizes an Action Card evaluated against Intervention Budget and cooldowns.
type CardCandidate struct {
	Kind        string        `json:"kind"`
	DedupeKey   string        `json:"dedupe_key"`
	StateDigest string        `json:"state_digest,omitempty"`
	Priority    EventPriority `json:"priority"`
	RiskLevel   string        `json:"risk_level"`
	Title       string        `json:"title,omitempty"`
}

// BudgetDecision captures the gate action and machine-readable reason for a CardCandidate.
type BudgetDecision struct {
	Action BudgetAction `json:"action"`
	Reason string       `json:"reason"`
}

// BudgetSnapshot reports sliding escalation ratios for operator telemetry.
type BudgetSnapshot struct {
	BudgetPct       int     `json:"budget_pct"`
	ProcessedEvents int     `json:"processed_events"`
	CardsCreated    int     `json:"cards_created"`
	EscalationPct   float64 `json:"escalation_pct"`
	Exceeded        bool    `json:"exceeded"`
	DeferredCount   int     `json:"deferred_count"`
}

// BudgetConfig configures the sliding Intervention Budget and per-dedupe_key cooldown.
type BudgetConfig struct {
	BudgetPct, MaxSamples  int
	Window, DedupeCooldown time.Duration
	Now                    func() time.Time
}

type budgetSample struct {
	at            time.Time
	events, cards int
}

type dedupeRecord struct {
	lastAt     time.Time
	lastDigest string
}

// IsBudgetExemptEventKind reports whether an event kind must not inflate the
// InterventionBudget processed_events denominator.
func IsBudgetExemptEventKind(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	return k == "friction_reported" || k == "friction_reported_high"
}

// InterventionBudget tracks sliding escalation ratios (cards_created / processed_events),
// per-dedupe_key cooldowns, and deferred low-risk digest candidates.
type InterventionBudget struct {
	mu       sync.Mutex
	cfg      BudgetConfig
	samples  []budgetSample
	cooldown map[string]dedupeRecord
	deferred []CardCandidate
}

// NewInterventionBudget creates a sliding InterventionBudget with bounded defaults.
func NewInterventionBudget(cfg BudgetConfig) *InterventionBudget {
	cfg.BudgetPct = max(5, min(50, cmp.Or(max(0, cfg.BudgetPct), DefaultInterventionBudgetPct)))
	cfg.Window = cmp.Or(max(time.Duration(0), cfg.Window), time.Hour)
	cfg.MaxSamples = cmp.Or(max(0, cfg.MaxSamples), 256)
	cfg.DedupeCooldown = max(time.Duration(0), cfg.DedupeCooldown)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &InterventionBudget{cfg: cfg, cooldown: make(map[string]dedupeRecord)}
}

// RecordProcessedEvents adds processed Desk events to the sliding budget denominator.
func (b *InterventionBudget) RecordProcessedEvents(count int) { b.record(count, 0, "", "") }

// RecordProcessedEventKind adds non-exempt events to the sliding budget denominator.
// Agent-originated friction_reported events are ignored so bursts cannot inflate the budget.
func (b *InterventionBudget) RecordProcessedEventKind(kind string, count int) {
	if IsBudgetExemptEventKind(kind) {
		return
	}
	b.record(count, 0, "", "")
}

// RecordCardPublished records a published Action Card and updates its dedupe cooldown.
func (b *InterventionBudget) RecordCardPublished(dedupeKey, stateDigest string) {
	b.record(0, 1, dedupeKey, stateDigest)
}

func (b *InterventionBudget) record(events, cards int, dedupeKey, stateDigest string) {
	if b == nil || (events <= 0 && cards <= 0) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.cfg.Now().UTC()
	b.pruneAndTotalsLocked(now)
	b.samples = append(b.samples, budgetSample{at: now, events: events, cards: cards})
	if len(b.samples) > b.cfg.MaxSamples {
		b.samples = b.samples[len(b.samples)-b.cfg.MaxSamples:]
	}
	if key := strings.TrimSpace(dedupeKey); key != "" {
		b.cooldown[key] = dedupeRecord{lastAt: now, lastDigest: strings.TrimSpace(stateDigest)}
	}
}

// EvaluateCard enforces P0 bypass, dedupe_key cooldown, and sliding Intervention Budget.
func (b *InterventionBudget) EvaluateCard(c CardCandidate) BudgetDecision {
	if b == nil {
		return BudgetDecision{BudgetActionAllow, "budget_disabled"}
	}
	if c.Priority == PriorityP0 {
		return BudgetDecision{BudgetActionAllow, "p0_bypass"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.cfg.Now().UTC()
	events, cards := b.pruneAndTotalsLocked(now)
	if isCooldownActive(b.cooldown, c.DedupeKey, c.StateDigest, now, b.cfg.DedupeCooldown) {
		return BudgetDecision{BudgetActionSuppressCooldown, "dedupe_cooldown"}
	}
	if events > 0 && float64(cards)*100.0 > float64(events)*float64(b.cfg.BudgetPct) &&
		c.Priority >= PriorityP2 && strings.EqualFold(strings.TrimSpace(c.RiskLevel), RiskLow) &&
		!strings.EqualFold(strings.TrimSpace(c.Kind), CardKindGateDecision) {
		key := strings.TrimSpace(c.DedupeKey)
		b.deferred = slices.DeleteFunc(b.deferred, func(x CardCandidate) bool { return key != "" && strings.TrimSpace(x.DedupeKey) == key })
		b.deferred = append(b.deferred, c)
		return BudgetDecision{BudgetActionDeferDigest, "intervention_budget_exceeded"}
	}
	return BudgetDecision{BudgetActionAllow, "within_budget"}
}

// DrainDeferredDigest returns and clears deferred low-risk candidates (e.g. on next P0/P1).
func (b *InterventionBudget) DrainDeferredDigest() []CardCandidate {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := slices.Clone(b.deferred)
	b.deferred = nil
	return out
}

// Snapshot returns current sliding window totals and escalation percentage.
func (b *InterventionBudget) Snapshot() BudgetSnapshot {
	if b == nil {
		return BudgetSnapshot{BudgetPct: DefaultInterventionBudgetPct}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	events, cards := b.pruneAndTotalsLocked(b.cfg.Now().UTC())
	pct := 0.0
	if events > 0 {
		pct = float64(cards) * 100.0 / float64(events)
	}
	return BudgetSnapshot{
		BudgetPct: b.cfg.BudgetPct, ProcessedEvents: events, CardsCreated: cards,
		EscalationPct: pct, Exceeded: events > 0 && pct > float64(b.cfg.BudgetPct), DeferredCount: len(b.deferred),
	}
}

func (b *InterventionBudget) pruneAndTotalsLocked(now time.Time) (events, cards int) {
	cutoff := now.Add(-b.cfg.Window)
	b.samples = slices.DeleteFunc(b.samples, func(s budgetSample) bool { return s.at.Before(cutoff) })
	pruneCooldownMap(b.cooldown, now, b.cfg.DedupeCooldown)
	for _, s := range b.samples {
		events, cards = events+s.events, cards+s.cards
	}
	return events, cards
}

func isCooldownActive(m map[string]dedupeRecord, rawKey, rawDigest string, now time.Time, cooldown time.Duration) bool {
	key, digest := strings.TrimSpace(rawKey), strings.TrimSpace(rawDigest)
	rec, ok := m[key]
	return key != "" && cooldown > 0 && ok && now.Sub(rec.lastAt) < cooldown &&
		(digest == "" || rec.lastDigest == "" || digest == rec.lastDigest)
}

func pruneCooldownMap(m map[string]dedupeRecord, now time.Time, cooldown time.Duration) {
	if cooldown > 0 {
		maps.DeleteFunc(m, func(_ string, rec dedupeRecord) bool { return rec.lastAt.Before(now.Add(-2 * cooldown)) })
	}
}
