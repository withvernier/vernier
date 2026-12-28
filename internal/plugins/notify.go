package plugins

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

// NotifyVisibility declares the 2D IFC visibility classification of a notification event.
type NotifyVisibility string

const (
	NotifyVisibilityPublic  NotifyVisibility = "public"
	NotifyVisibilityPrivate NotifyVisibility = "private"
)

// NotifyDispatchStatus describes the server-side gateway outcome for one notification envelope.
type NotifyDispatchStatus string

const (
	NotifyStatusSent               NotifyDispatchStatus = "sent"
	NotifyStatusDroppedIFC         NotifyDispatchStatus = "dropped_ifc"
	NotifyStatusSuppressedCooldown NotifyDispatchStatus = "suppressed_cooldown"
	NotifyStatusDeferredDigest     NotifyDispatchStatus = "deferred_digest"
	NotifyStatusBlockedSecret      NotifyDispatchStatus = "blocked_secret"
	NotifyStatusRejectedInvalid    NotifyDispatchStatus = "rejected_invalid"
	NotifyStatusFailed             NotifyDispatchStatus = "failed"

	defaultNotifyDedupeCooldown = time.Minute
)

type notifyDedupeRecord struct {
	at       time.Time
	digest   string
	priority pluginapi.NotifyPriority
}

// NotifySender dispatches validated, redacted notify.v1 payloads over plugin IPC.
// *Registry implements NotifySender.
type NotifySender interface {
	SendNotification(ctx context.Context, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error)
}

// NotifyEnvelope wraps a notify.v1 event with server-side 2D IFC visibility metadata.
// Visibility and Private are never serialized over plugin IPC.
type NotifyEnvelope struct {
	Event          pluginapi.NotifyEvent
	Visibility     NotifyVisibility
	Private        bool
	IdempotencyKey string
	Channel        string
}

// NotifyDispatchResult captures the gateway disposition and optional plugin delivery receipt.
type NotifyDispatchResult struct {
	Status         NotifyDispatchStatus        `json:"status"`
	BudgetDecision coordinator.BudgetDecision  `json:"budget_decision,omitempty"`
	SendResult     *pluginapi.NotifySendResult `json:"send_result,omitempty"`
	DigestAttached int                         `json:"digest_attached,omitempty"`
	StrippedRunes  int                         `json:"stripped_runes,omitempty"`
}

// NotifyDispatcherStats reports aggregate operational counters for non-private events only.
// Private events are hard-dropped before counters per ADR-0064 (zero side-channel leakage).
type NotifyDispatcherStats struct {
	Sent               int64 `json:"sent"`
	SuppressedCooldown int64 `json:"suppressed_cooldown"`
	DeferredDigest     int64 `json:"deferred_digest"`
	BlockedSecret      int64 `json:"blocked_secret"`
	RejectedInvalid    int64 `json:"rejected_invalid"`
	SendErrors         int64 `json:"send_errors"`
	PendingDigest      int   `json:"pending_digest"`
}

// NotifyDispatcherConfig configures the server-side IFC, redaction, and InterventionBudget gateway.
type NotifyDispatcherConfig struct {
	Sender        NotifySender
	Budget        *coordinator.InterventionBudget
	BudgetConfig  coordinator.BudgetConfig
	RedactionMode pluginapi.NotifyRedactionMode
	Now           func() time.Time
}

// NotifyDispatcher enforces Vernier's server-side notification gateway before any plugin IPC:
// (1) 2D IFC hard-drop on private events (zero budget/counter side effects),
// (2) StripIngressUnicode + monotonic redaction_mode + ADR-0048 strict schema validation,
// (3) fail-closed CheckNoSecrets on the outbound payload,
// (4) coordinator.InterventionBudget throttling (P0 bypass, dedupe cooldown, deferred digest),
// (5) out-of-process RPC dispatch through Registry.
type NotifyDispatcher struct {
	sender         NotifySender
	budget         *coordinator.InterventionBudget
	redactionMode  pluginapi.NotifyRedactionMode
	now            func() time.Time
	dedupeCooldown time.Duration

	mu             sync.Mutex
	inFlightDedupe map[string]struct{}
	sentDedupe     map[string]notifyDedupeRecord
	deferred       []pluginapi.NotifyDigestItem
	stats          NotifyDispatcherStats
}

// NewNotifyDispatcher constructs a NotifyDispatcher with validated defaults.
func NewNotifyDispatcher(cfg NotifyDispatcherConfig) (*NotifyDispatcher, error) {
	if cfg.Sender == nil {
		return nil, errors.New("plugins notify: Sender is required")
	}
	mode := cmp.Or(cfg.RedactionMode, pluginapi.NotifyRedactionSummary)
	if !pluginapi.IsValidNotifyRedactionMode(mode) {
		return nil, fmt.Errorf("%w: unsupported redaction_mode %q", pluginapi.ErrInvalidNotifyEvent, mode)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	budget := cfg.Budget
	if budget == nil {
		bCfg := cfg.BudgetConfig
		if bCfg.Now == nil {
			bCfg.Now = nowFn
		}
		budget = coordinator.NewInterventionBudget(bCfg)
	}
	return &NotifyDispatcher{
		sender:         cfg.Sender,
		budget:         budget,
		redactionMode:  mode,
		now:            nowFn,
		dedupeCooldown: cmp.Or(max(time.Duration(0), cfg.BudgetConfig.DedupeCooldown), defaultNotifyDedupeCooldown),
		inFlightDedupe: make(map[string]struct{}),
		sentDedupe:     make(map[string]notifyDedupeRecord),
	}, nil
}

// CheckOutboundNotifySafe fails closed if any outbound field or serialized notify.v1 payload
// contains a detected secret. Raw secret values are never included in errors.
func CheckOutboundNotifySafe(ctx context.Context, params pluginapi.NotifySendParams) error {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("%w: marshal notify payload: %w", ErrOutboundSecretBlocked, err)
	}
	hasSecrets, findings, err := security.HasSecrets(ctx, string(raw))
	if err != nil {
		return fmt.Errorf("%w: secret detector unavailable: %w", ErrOutboundSecretBlocked, err)
	}
	if hasSecrets {
		return fmt.Errorf("%w: detected %s", ErrOutboundSecretBlocked, security.FormatRuleIDs(findings))
	}
	return nil
}

// SendNotification validates params, blocks outbound secrets, invokes notify/send over IPC,
// and sanitizes plugin response strings.
func (r *Registry) SendNotification(ctx context.Context, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	if err := params.Validate(); err != nil {
		return pluginapi.NotifySendResult{}, err
	}
	if err := CheckOutboundNotifySafe(ctx, params); err != nil {
		return pluginapi.NotifySendResult{}, err
	}
	var res pluginapi.NotifySendResult
	if err := r.callCapability(ctx, pluginapi.CapabilityNotifySend, pluginapi.MethodNotifySend, params, &res); err != nil {
		return pluginapi.NotifySendResult{}, err
	}
	res.MessageID, _ = SanitizeEgressText(res.MessageID)
	res.Provider, _ = SanitizeEgressText(res.Provider)
	return res, nil
}

// RecordProcessedEvents feeds non-private Desk event volume into the InterventionBudget denominator.
func (d *NotifyDispatcher) RecordProcessedEvents(count int) {
	if d != nil && d.budget != nil {
		d.budget.RecordProcessedEvents(count)
	}
}

// RecordProcessedEventKind feeds non-exempt Desk event volume into the InterventionBudget denominator.
func (d *NotifyDispatcher) RecordProcessedEventKind(kind string, count int) {
	if d != nil && d.budget != nil {
		d.budget.RecordProcessedEventKind(kind, count)
	}
}

// BudgetSnapshot returns the current InterventionBudget sliding window telemetry.
func (d *NotifyDispatcher) BudgetSnapshot() coordinator.BudgetSnapshot {
	if d == nil || d.budget == nil {
		return coordinator.BudgetSnapshot{BudgetPct: coordinator.DefaultInterventionBudgetPct}
	}
	return d.budget.Snapshot()
}

// Stats returns operational counters for non-private notifications only.
func (d *NotifyDispatcher) Stats() NotifyDispatcherStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.stats
	st.PendingDigest = len(d.deferred)
	return st
}

// PendingDigest returns a snapshot of currently deferred digest items.
func (d *NotifyDispatcher) PendingDigest() []pluginapi.NotifyDigestItem {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.deferred)
}

// Dispatch enforces 2D IFC, sanitization, ADR-0048 validation, secret blocking,
// InterventionBudget throttling, and RPC delivery for a single notification envelope.
func (d *NotifyDispatcher) Dispatch(ctx context.Context, env NotifyEnvelope) (NotifyDispatchResult, error) {
	if env.isPrivate() {
		return NotifyDispatchResult{Status: NotifyStatusDroppedIFC}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	params, stripped, err := d.prepareOutboundParams(env)
	if err != nil {
		d.incStat(func(s *NotifyDispatcherStats) { s.RejectedInvalid++ })
		return NotifyDispatchResult{Status: NotifyStatusRejectedInvalid, StrippedRunes: stripped}, err
	}
	if err := CheckOutboundNotifySafe(ctx, params); err != nil {
		d.incStat(func(s *NotifyDispatcherStats) { s.BlockedSecret++ })
		return NotifyDispatchResult{Status: NotifyStatusBlockedSecret, StrippedRunes: stripped}, err
	}

	candidate := buildBudgetCandidate(params.Event)
	decision := d.budget.EvaluateCard(candidate)
	switch decision.Action {
	case coordinator.BudgetActionSuppressCooldown:
		d.incStat(func(s *NotifyDispatcherStats) { s.SuppressedCooldown++ })
		return NotifyDispatchResult{Status: NotifyStatusSuppressedCooldown, BudgetDecision: decision, StrippedRunes: stripped}, nil
	case coordinator.BudgetActionDeferDigest:
		d.enqueueDeferred(params.Event)
		d.incStat(func(s *NotifyDispatcherStats) { s.DeferredDigest++ })
		return NotifyDispatchResult{Status: NotifyStatusDeferredDigest, BudgetDecision: decision, StrippedRunes: stripped}, nil
	}

	if reason, ok := d.reserveDedupe(params.Event); !ok {
		d.incStat(func(s *NotifyDispatcherStats) { s.SuppressedCooldown++ })
		dec := coordinator.BudgetDecision{Action: coordinator.BudgetActionSuppressCooldown, Reason: reason}
		return NotifyDispatchResult{Status: NotifyStatusSuppressedCooldown, BudgetDecision: dec, StrippedRunes: stripped}, nil
	}
	delivered := false
	defer func() { d.finishDedupe(params.Event, delivered) }()

	res, err := d.deliverAllowed(ctx, params, decision, stripped)
	delivered = err == nil && res.Status == NotifyStatusSent
	return res, err
}

// FlushDigest sends all pending deferred notifications as a shift.summary event.
// Returns flushed=false when there are no pending deferred items.
func (d *NotifyDispatcher) FlushDigest(ctx context.Context, projectID, channel string) (NotifyDispatchResult, bool, error) {
	d.mu.Lock()
	pendingCount := len(d.deferred)
	d.mu.Unlock()
	if pendingCount == 0 {
		return NotifyDispatchResult{}, false, nil
	}
	ev := pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventShiftSummary,
		Priority:      pluginapi.NotifyPriorityP1,
		RiskLevel:     pluginapi.NotifyRiskMedium,
		RedactionMode: d.redactionMode,
		ProjectID:     projectID,
		OccurredAt:    d.now().UTC(),
	}
	if d.redactionMode == pluginapi.NotifyRedactionSummary {
		ev.Title = fmt.Sprintf("Deferred notifications digest (%d)", pendingCount)
	}
	res, err := d.Dispatch(ctx, NotifyEnvelope{
		Event:      ev,
		Visibility: NotifyVisibilityPublic,
		Channel:    channel,
	})
	return res, true, err
}

func (d *NotifyDispatcher) deliverAllowed(
	ctx context.Context,
	params pluginapi.NotifySendParams,
	decision coordinator.BudgetDecision,
	stripped int,
) (NotifyDispatchResult, error) {
	var attachedItems []pluginapi.NotifyDigestItem
	if shouldAttachDigest(params.Event) {
		remaining := pluginapi.MaxNotifyDigestItems - len(params.Event.DigestItems)
		if remaining > 0 {
			attachedItems = d.peekDeferred(params.Event.RedactionMode, remaining)
			if len(attachedItems) > 0 {
				params.Event.DigestItems = append(slices.Clone(params.Event.DigestItems), attachedItems...)
				if err := params.Validate(); err != nil {
					d.incStat(func(s *NotifyDispatcherStats) { s.RejectedInvalid++ })
					return NotifyDispatchResult{Status: NotifyStatusRejectedInvalid, BudgetDecision: decision, StrippedRunes: stripped}, err
				}
				if err := CheckOutboundNotifySafe(ctx, params); err != nil {
					d.incStat(func(s *NotifyDispatcherStats) { s.BlockedSecret++ })
					return NotifyDispatchResult{Status: NotifyStatusBlockedSecret, BudgetDecision: decision, StrippedRunes: stripped}, err
				}
			}
		}
	}

	sendRes, err := d.sender.SendNotification(ctx, params)
	if err != nil {
		d.incStat(func(s *NotifyDispatcherStats) { s.SendErrors++ })
		return NotifyDispatchResult{Status: NotifyStatusFailed, BudgetDecision: decision, StrippedRunes: stripped}, err
	}

	d.budget.RecordCardPublished(params.Event.DedupeKey, params.Event.StateDigest)
	if len(attachedItems) > 0 && d.commitDeferredDrain(attachedItems) == 0 {
		_ = d.budget.DrainDeferredDigest()
	}
	d.incStat(func(s *NotifyDispatcherStats) { s.Sent++ })
	return NotifyDispatchResult{
		Status:         NotifyStatusSent,
		BudgetDecision: decision,
		SendResult:     &sendRes,
		DigestAttached: len(attachedItems),
		StrippedRunes:  stripped,
	}, nil
}

func (d *NotifyDispatcher) prepareOutboundParams(env NotifyEnvelope) (pluginapi.NotifySendParams, int, error) {
	ev := env.Event
	if ev.SchemaVersion == "" {
		ev.SchemaVersion = pluginapi.NotifySchemaVersion
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = d.now().UTC()
	}

	ev, idempKey, channel, stripped := stripNotifyUnicode(ev, env.IdempotencyKey, env.Channel)

	// Enforce ADR-0048 surveillance ban AFTER Unicode stripping and BEFORE metadata_only redaction.
	for k := range ev.Attributes {
		if pluginapi.IsForbiddenSurveillanceKey(k) {
			return pluginapi.NotifySendParams{}, stripped, fmt.Errorf("%w: %w: attribute %q",
				pluginapi.ErrInvalidNotifyEvent, pluginapi.ErrSurveillanceFieldForbidden, k)
		}
	}
	mode, err := d.resolveRedactionMode(ev.RedactionMode)
	if err != nil {
		return pluginapi.NotifySendParams{}, stripped, err
	}
	redacted, err := ev.ApplyRedaction(mode)
	if err != nil {
		return pluginapi.NotifySendParams{}, stripped, err
	}
	params := pluginapi.NotifySendParams{
		Event:          redacted,
		IdempotencyKey: idempKey,
		Channel:        channel,
	}
	if err := params.Validate(); err != nil {
		return pluginapi.NotifySendParams{}, stripped, err
	}
	return params, stripped, nil
}

func (d *NotifyDispatcher) resolveRedactionMode(requested pluginapi.NotifyRedactionMode) (pluginapi.NotifyRedactionMode, error) {
	if requested != "" && !pluginapi.IsValidNotifyRedactionMode(requested) {
		return "", fmt.Errorf("%w: unsupported redaction_mode %q", pluginapi.ErrInvalidNotifyEvent, requested)
	}
	// Monotonic narrowing: server-configured metadata_only cannot be relaxed to summary.
	if d.redactionMode == pluginapi.NotifyRedactionMetadataOnly || requested == pluginapi.NotifyRedactionMetadataOnly {
		return pluginapi.NotifyRedactionMetadataOnly, nil
	}
	if requested == "" {
		return d.redactionMode, nil
	}
	return requested, nil
}

func (e NotifyEnvelope) isPrivate() bool {
	if e.Private {
		return true
	}
	cleanVis, _ := security.StripIngressUnicode(string(e.Visibility))
	vis := strings.TrimSpace(cleanVis)
	if vis != "" && !strings.EqualFold(vis, string(NotifyVisibilityPublic)) {
		return true
	}
	for k, v := range e.Event.Attributes {
		ck, _ := security.StripIngressUnicode(k)
		cv, _ := security.StripIngressUnicode(v)
		lk := strings.ToLower(strings.TrimSpace(ck))
		if lk == "private" || lk == "is_private" {
			return true
		}
		if (lk == "visibility" || lk == "scope" || lk == "classification") &&
			!strings.EqualFold(strings.TrimSpace(cv), string(NotifyVisibilityPublic)) {
			return true
		}
	}
	return false
}

func stripNotifyUnicode(ev pluginapi.NotifyEvent, idempKey, channel string) (pluginapi.NotifyEvent, string, string, int) {
	total := 0
	strip := func(s string) string {
		clean, n := security.StripIngressUnicode(s)
		total += n
		return clean
	}

	ev.EventID = strip(ev.EventID)
	ev.ProjectID = strip(ev.ProjectID)
	ev.TaskKey = strip(ev.TaskKey)
	ev.DedupeKey = strip(ev.DedupeKey)
	ev.StateDigest = strip(ev.StateDigest)
	ev.Title = strip(ev.Title)
	ev.Summary = strip(ev.Summary)
	ev.DeepLink = strip(ev.DeepLink)
	if len(ev.Attributes) > 0 {
		cleanAttrs := make(map[string]string, len(ev.Attributes))
		for k, v := range maps.Clone(ev.Attributes) {
			cleanAttrs[strip(k)] = strip(v)
		}
		ev.Attributes = cleanAttrs
	}
	if len(ev.DigestItems) > 0 {
		items := slices.Clone(ev.DigestItems)
		for i := range items {
			items[i].TaskKey = strip(items[i].TaskKey)
			items[i].DedupeKey = strip(items[i].DedupeKey)
			items[i].Title = strip(items[i].Title)
		}
		ev.DigestItems = items
	}
	return ev, strip(idempKey), strip(channel), total
}

func buildBudgetCandidate(ev pluginapi.NotifyEvent) coordinator.CardCandidate {
	return coordinator.CardCandidate{
		Kind:        string(ev.Kind),
		DedupeKey:   ev.DedupeKey,
		StateDigest: ev.StateDigest,
		Priority:    mapNotifyPriority(ev.Priority),
		RiskLevel:   effectiveRiskLevel(ev.Priority, ev.RiskLevel),
		Title:       ev.Title,
	}
}

func mapNotifyPriority(p pluginapi.NotifyPriority) coordinator.EventPriority {
	switch p {
	case pluginapi.NotifyPriorityP0:
		return coordinator.PriorityP0
	case pluginapi.NotifyPriorityP1:
		return coordinator.PriorityP1
	case pluginapi.NotifyPriorityP2:
		return coordinator.PriorityP2
	default:
		return coordinator.PriorityP3
	}
}

func effectiveRiskLevel(p pluginapi.NotifyPriority, explicit pluginapi.NotifyRiskLevel) string {
	if explicit != "" {
		return string(explicit)
	}
	if p == pluginapi.NotifyPriorityP0 || p == pluginapi.NotifyPriorityP1 {
		return coordinator.RiskHigh
	}
	return coordinator.RiskLow
}

func shouldAttachDigest(ev pluginapi.NotifyEvent) bool {
	return ev.Priority == pluginapi.NotifyPriorityP0 ||
		ev.Priority == pluginapi.NotifyPriorityP1 ||
		ev.Kind == pluginapi.NotifyEventShiftSummary
}

func (d *NotifyDispatcher) enqueueDeferred(ev pluginapi.NotifyEvent) {
	item := pluginapi.NotifyDigestItem{
		Kind:       ev.Kind,
		Priority:   ev.Priority,
		TaskKey:    ev.TaskKey,
		DedupeKey:  ev.DedupeKey,
		Title:      ev.Title,
		OccurredAt: ev.OccurredAt,
	}
	if d.redactionMode == pluginapi.NotifyRedactionMetadataOnly || ev.RedactionMode == pluginapi.NotifyRedactionMetadataOnly {
		item.Title = ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if key := strings.TrimSpace(item.DedupeKey); key != "" {
		d.deferred = slices.DeleteFunc(d.deferred, func(x pluginapi.NotifyDigestItem) bool {
			return strings.TrimSpace(x.DedupeKey) == key
		})
	}
	d.deferred = append(d.deferred, item)
	if len(d.deferred) > pluginapi.MaxNotifyDigestItems {
		d.deferred = d.deferred[len(d.deferred)-pluginapi.MaxNotifyDigestItems:]
	}
}

func (d *NotifyDispatcher) peekDeferred(mode pluginapi.NotifyRedactionMode, limit int) []pluginapi.NotifyDigestItem {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := min(len(d.deferred), limit)
	if n <= 0 {
		return nil
	}
	out := slices.Clone(d.deferred[:n])
	if mode == pluginapi.NotifyRedactionMetadataOnly {
		for i := range out {
			out[i].Title = ""
		}
	}
	return out
}

func (d *NotifyDispatcher) commitDeferredDrain(drained []pluginapi.NotifyDigestItem) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, target := range drained {
		idx := slices.IndexFunc(d.deferred, func(cur pluginapi.NotifyDigestItem) bool {
			return cur.Kind == target.Kind &&
				cur.Priority == target.Priority &&
				cur.TaskKey == target.TaskKey &&
				cur.DedupeKey == target.DedupeKey &&
				cur.OccurredAt.Equal(target.OccurredAt)
		})
		if idx >= 0 {
			d.deferred = slices.Delete(d.deferred, idx, idx+1)
		}
	}
	return len(d.deferred)
}

func (d *NotifyDispatcher) incStat(fn func(*NotifyDispatcherStats)) {
	d.mu.Lock()
	fn(&d.stats)
	d.mu.Unlock()
}

func (d *NotifyDispatcher) reserveDedupe(ev pluginapi.NotifyEvent) (string, bool) {
	key := strings.TrimSpace(ev.DedupeKey)
	if key == "" {
		return "", true
	}
	now, digest := d.now().UTC(), strings.TrimSpace(ev.StateDigest)
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, busy := d.inFlightDedupe[key]; busy {
		return "dedupe_in_flight", false
	}
	if d.dedupeCooldown > 0 && len(d.sentDedupe) > 0 {
		maps.DeleteFunc(d.sentDedupe, func(_ string, rec notifyDedupeRecord) bool { return now.Sub(rec.at) >= d.dedupeCooldown })
		if rec, ok := d.sentDedupe[key]; ok && (digest == "" || rec.digest == "" || digest == rec.digest) &&
			!(ev.Priority == pluginapi.NotifyPriorityP0 && rec.priority != pluginapi.NotifyPriorityP0) {
			return "dedupe_cooldown", false
		}
	}
	if d.inFlightDedupe == nil {
		d.inFlightDedupe = make(map[string]struct{})
	}
	d.inFlightDedupe[key] = struct{}{}
	return "", true
}

func (d *NotifyDispatcher) finishDedupe(ev pluginapi.NotifyEvent, delivered bool) {
	key := strings.TrimSpace(ev.DedupeKey)
	if key == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.inFlightDedupe, key)
	if delivered && d.dedupeCooldown > 0 {
		if d.sentDedupe == nil {
			d.sentDedupe = make(map[string]notifyDedupeRecord)
		}
		d.sentDedupe[key] = notifyDedupeRecord{at: d.now().UTC(), digest: strings.TrimSpace(ev.StateDigest), priority: ev.Priority}
	}
}
