package plugins

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	// DefaultEventDeliverTimeout caps a single plugin events/deliver RPC so a slow plugin never stalls the bus.
	DefaultEventDeliverTimeout = 5 * time.Second
	defaultIngressDedupCap     = 4096
)

var (
	// ErrIngressUnauthorizedUser indicates an inbound command's user is not on the fail-closed allowlist.
	ErrIngressUnauthorizedUser = errors.New("plugins: ingress user not allowed")
	// ErrIngressUnauthorizedChannel indicates an inbound command arrived from a disallowed channel.
	ErrIngressUnauthorizedChannel = errors.New("plugins: ingress channel not allowed")
	// ErrIngressReplay indicates a duplicate (source_plugin, update_id) or (review_id, rev) replay.
	ErrIngressReplay = errors.New("plugins: duplicate ingress update or decision")
	// ErrIngressDecisionForbidden indicates a remote decision failed the single-private-user opt-in guard.
	ErrIngressDecisionForbidden = errors.New("plugins: remote decision not permitted by policy")
	// ErrIngressSecretBlocked indicates inbound text contained a detected secret and was rejected fail-closed.
	ErrIngressSecretBlocked = errors.New("plugins: inbound content blocked due to secret detection")
	// ErrIngressHandlerMissing indicates no callback is registered for the command's kind.
	ErrIngressHandlerMissing = errors.New("plugins: ingress handler not configured")
)

// EventDeliverer delivers a validated, sanitized EventEnvelope to one subscribed plugin.
// *Registry implements EventDeliverer.
type EventDeliverer interface {
	DeliverEvent(ctx context.Context, pluginID string, ev pluginapi.EventEnvelope) error
}

// EventDeliveryResult records the delivery outcome for one matched subscriber.
type EventDeliveryResult struct {
	PluginID string `json:"plugin_id"`
	Error    string `json:"error,omitempty"`
	TimedOut bool   `json:"timed_out,omitempty"`
}

// EventPublishReport summarizes 2D IFC gating, sanitization, routing, and per-plugin fan-out outcomes.
type EventPublishReport struct {
	EventID        string                `json:"event_id,omitempty"`
	EventType      string                `json:"event_type,omitempty"`
	DroppedPrivate bool                  `json:"dropped_private,omitempty"`
	ValidationErr  string                `json:"validation_err,omitempty"`
	Matched        int                   `json:"matched"`
	Delivered      int                   `json:"delivered"`
	Failed         int                   `json:"failed"`
	Warnings       []string              `json:"warnings,omitempty"`
	Results        []EventDeliveryResult `json:"results,omitempty"`
}

// EventBus routes validated, sanitized public events.v1 envelopes to subscribed plugins
// with 2D IFC private hard-drop and bounded per-plugin delivery timeouts.
type EventBus struct {
	deliverer      EventDeliverer
	deliverTimeout time.Duration

	mu   sync.RWMutex
	subs map[string][]string
}

// NewEventBus constructs an EventBus backed by deliverer with a bounded per-plugin timeout.
func NewEventBus(deliverer EventDeliverer, deliverTimeout time.Duration) *EventBus {
	timeout := cmp.Or(max(deliverTimeout, 0), DefaultEventDeliverTimeout)
	return &EventBus{
		deliverer:      deliverer,
		deliverTimeout: timeout,
		subs:           make(map[string][]string),
	}
}

// Subscribe registers or replaces event filter globs for pluginID.
// Passing no valid non-empty filters removes any existing subscription (fail-closed).
func (b *EventBus) Subscribe(pluginID string, filters []string) {
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return
	}
	cleaned := cleanEventFilters(filters)
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(cleaned) == 0 {
		delete(b.subs, id)
		return
	}
	b.subs[id] = cleaned
}

// Unsubscribe removes pluginID from event fan-out.
func (b *EventBus) Unsubscribe(pluginID string) {
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return
	}
	b.mu.Lock()
	delete(b.subs, id)
	b.mu.Unlock()
}

// Subscribers returns a defensive copy of all active plugin subscriptions.
func (b *EventBus) Subscribers() map[string][]string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make(map[string][]string, len(b.subs))
	for id, filters := range b.subs {
		out[id] = slices.Clone(filters)
	}
	return out
}

// Publish enforces 2D IFC private hard-drop, sanitizes Summary and Attributes, validates
// the EventEnvelope, and fans out concurrently with bounded per-plugin timeouts.
func (b *EventBus) Publish(ctx context.Context, ev pluginapi.EventEnvelope, confidentiality string) EventPublishReport {
	if isEventPrivate(confidentiality, ev) {
		return EventPublishReport{DroppedPrivate: true}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	sanitized, warnings := sanitizeEventEnvelope(ev)
	report := EventPublishReport{
		EventID:   sanitized.EventID,
		EventType: sanitized.Type,
		Warnings:  warnings,
	}
	if err := pluginapi.ValidateEventEnvelope(sanitized); err != nil {
		report.ValidationErr = err.Error()
		return report
	}

	targets := b.matchingSubscribers(sanitized.Type)
	report.Matched = len(targets)
	if len(targets) == 0 || b.deliverer == nil {
		return report
	}

	results := make([]EventDeliveryResult, len(targets))
	var wg sync.WaitGroup
	for i, pluginID := range targets {
		wg.Add(1)
		go func(idx int, id string) {
			defer wg.Done()
			results[idx] = b.deliverToOne(ctx, id, sanitized)
		}(i, pluginID)
	}
	wg.Wait()

	for _, res := range results {
		if res.Error == "" {
			report.Delivered++
		} else {
			report.Failed++
		}
	}
	report.Results = results
	return report
}

func (b *EventBus) matchingSubscribers(eventType string) []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	var targets []string
	for id, filters := range b.subs {
		for _, pattern := range filters {
			if pluginapi.MatchEventFilter(pattern, eventType) {
				targets = append(targets, id)
				break
			}
		}
	}
	slices.Sort(targets)
	return targets
}

func (b *EventBus) deliverToOne(ctx context.Context, pluginID string, ev pluginapi.EventEnvelope) EventDeliveryResult {
	callCtx, cancel := context.WithTimeout(ctx, b.deliverTimeout)
	defer cancel()

	evCopy := ev
	evCopy.Attributes = maps.Clone(ev.Attributes)

	err := deliverEventSafe(callCtx, b.deliverer, pluginID, evCopy)
	if err == nil {
		return EventDeliveryResult{PluginID: pluginID}
	}
	cleanErr, _ := SanitizeEgressText(err.Error())
	return EventDeliveryResult{
		PluginID: pluginID,
		Error:    cleanErr,
		TimedOut: errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded),
	}
}

func deliverEventSafe(ctx context.Context, deliverer EventDeliverer, pluginID string, ev pluginapi.EventEnvelope) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("event deliverer %q panicked: %v", pluginID, rec)
		}
	}()
	return deliverer.DeliverEvent(ctx, pluginID, ev)
}

// DeliverEvent implements EventDeliverer on *Registry, invoking events/deliver over plugin IPC.
func (r *Registry) DeliverEvent(ctx context.Context, pluginID string, ev pluginapi.EventEnvelope) error {
	if err := pluginapi.ValidateEventEnvelope(ev); err != nil {
		return err
	}
	id := strings.TrimSpace(pluginID)
	if !r.hasEnabledCapability(id, pluginapi.CapabilityEventsSubscribe) {
		return fmt.Errorf("%w: %s (%s)", ErrCapabilityUnavailable, id, pluginapi.CapabilityEventsSubscribe)
	}
	var res pluginapi.EventDeliverResult
	err := r.withPluginWorker(ctx, id, func(callCtx context.Context, w *managedWorker) error {
		return w.client.Call(callCtx, pluginapi.MethodEventsDeliver, pluginapi.EventDeliverParams{Event: ev}, &res)
	})
	if err != nil {
		return err
	}
	if !res.Accepted && res.Reason != "" {
		reason, _ := SanitizeEgressText(res.Reason)
		return fmt.Errorf("plugins event_bus: plugin %s rejected event: %s", id, reason)
	}
	return nil
}

func (r *Registry) hasEnabledCapability(id string, cap pluginapi.Capability) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[id]
	return ok && entry.enabled && entry.pin != nil && entry.state != PluginStatePausedDrift &&
		entry.discovered.Manifest != nil && slices.Contains(entry.discovered.Manifest.Capabilities, cap)
}

func isEventPrivate(confidentiality string, ev pluginapi.EventEnvelope) bool {
	cleanConf, _ := security.StripIngressUnicode(confidentiality)
	conf := strings.ToLower(strings.TrimSpace(cleanConf))
	if conf != "" && conf != "public" {
		return true
	}
	for k, v := range ev.Attributes {
		ck, _ := security.StripIngressUnicode(k)
		cv, _ := security.StripIngressUnicode(v)
		lk := strings.ToLower(strings.TrimSpace(ck))
		if lk == "private" || lk == "is_private" {
			return true
		}
		if (lk == "visibility" || lk == "confidentiality" || lk == "classification") &&
			!strings.EqualFold(strings.TrimSpace(cv), "public") {
			return true
		}
	}
	return false
}

func sanitizeEventEnvelope(ev pluginapi.EventEnvelope) (pluginapi.EventEnvelope, []string) {
	var warnings []string
	strip := func(s string) string {
		clean, n := security.StripIngressUnicode(s)
		if n > 0 {
			warnings = append(warnings, fmt.Sprintf("egress: stripped %d invisible Unicode rune(s)", n))
		}
		return clean
	}

	out := ev
	out.SchemaVersion = strip(ev.SchemaVersion)
	out.EventID = strip(ev.EventID)
	out.Type = strip(ev.Type)
	out.ProjectID = strip(ev.ProjectID)
	out.TaskKey = strip(ev.TaskKey)
	out.Part = strip(ev.Part)
	out.GateLevel = strip(ev.GateLevel)
	out.DeepLinkURI = strip(ev.DeepLinkURI)
	out.Timestamp = strip(ev.Timestamp)

	cleanSummary, w := SanitizeEgressText(ev.Summary)
	out.Summary = cleanSummary
	warnings = append(warnings, w...)

	if len(ev.Attributes) > 0 {
		cleanAttrs := make(map[string]string, len(ev.Attributes))
		for k, v := range ev.Attributes {
			ck := strip(k)
			cv, aw := SanitizeEgressText(v)
			cleanAttrs[ck] = cv
			warnings = append(warnings, aw...)
		}
		out.Attributes = cleanAttrs
	} else {
		out.Attributes = nil
	}
	return out, dedupeStrings(warnings)
}

func cleanEventFilters(filters []string) []string {
	if len(filters) == 0 {
		return nil
	}
	out := make([]string, 0, len(filters))
	for _, f := range filters {
		trimmed := strings.TrimSpace(f)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return dedupeStrings(out)
}

// IngressPolicy configures fail-closed allowlist and remote decision opt-in rules for IngressGate.
type IngressPolicy struct {
	AllowedUsers                   map[string]bool
	AllowedChannelID               string
	AllowRemoteDecisions           bool
	RequirePrivateChatForDecisions bool
}

// IngressHandler routes validated, authorized, sanitized inbound commands to host callbacks.
type IngressHandler struct {
	OnSignal   func(ctx context.Context, cmd pluginapi.IngressCommand) error
	OnPrompt   func(ctx context.Context, cmd pluginapi.IngressCommand) error
	OnReply    func(ctx context.Context, cmd pluginapi.IngressCommand) error
	OnCommand  func(ctx context.Context, cmd pluginapi.IngressCommand) error
	OnDecision func(ctx context.Context, cmd pluginapi.IngressCommand) error
}

type ingressUpdateKey struct {
	sourcePlugin string
	updateID     string
}

type ingressDecisionKey struct {
	reviewID int64
	rev      int64
}

type boundedKeySet[K comparable] struct {
	cap   int
	order []K
	items map[K]struct{}
}

func newBoundedKeySet[K comparable](capacity int) boundedKeySet[K] {
	c := cmp.Or(max(capacity, 0), defaultIngressDedupCap)
	return boundedKeySet[K]{
		cap:   c,
		items: make(map[K]struct{}, min(c, 64)),
	}
}

func (s *boundedKeySet[K]) contains(k K) bool {
	_, ok := s.items[k]
	return ok
}

func (s *boundedKeySet[K]) add(k K) {
	if _, exists := s.items[k]; exists {
		return
	}
	if len(s.order) >= s.cap {
		delete(s.items, s.order[0])
		s.order = s.order[1:]
	}
	s.order = append(s.order, k)
	s.items[k] = struct{}{}
}

// IngressGate enforces fail-closed user/channel allowlisting, Unicode stripping,
// secret blocking, bounded replay protection, and single-private-user decision opt-in
// before invoking host IngressHandler callbacks.
type IngressGate struct {
	allowedUsers                   map[string]bool
	allowedChannelID               string
	allowRemoteDecisions           bool
	requirePrivateChatForDecisions bool
	handler                        IngressHandler

	mu            sync.Mutex
	seenUpdates   boundedKeySet[ingressUpdateKey]
	seenDecisions boundedKeySet[ingressDecisionKey]
}

// NewIngressGate creates a fail-closed IngressGate with bounded replay deduplication.
func NewIngressGate(policy IngressPolicy, handler IngressHandler, maxDedupEntries int) *IngressGate {
	users := make(map[string]bool, len(policy.AllowedUsers))
	for rawUser, allowed := range policy.AllowedUsers {
		if !allowed {
			continue
		}
		if u := strings.TrimSpace(rawUser); u != "" {
			users[u] = true
		}
	}
	return &IngressGate{
		allowedUsers:                   users,
		allowedChannelID:               strings.TrimSpace(policy.AllowedChannelID),
		allowRemoteDecisions:           policy.AllowRemoteDecisions,
		requirePrivateChatForDecisions: true, // Always enforce private chat for remote decisions per ADR-0064.
		handler:                        handler,
		seenUpdates:                    newBoundedKeySet[ingressUpdateKey](maxDedupEntries),
		seenDecisions:                  newBoundedKeySet[ingressDecisionKey](maxDedupEntries),
	}
}

// Handle validates, authorizes, sanitizes, deduplicates, and dispatches one IngressCommand.
func (g *IngressGate) Handle(ctx context.Context, cmd pluginapi.IngressCommand) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd = sanitizeIngressCommand(cmd)
	if err := pluginapi.ValidateIngressCommand(cmd); err != nil {
		return err
	}
	if err := g.authorize(cmd); err != nil {
		return err
	}
	if err := checkInboundNoSecrets(ctx, cmd); err != nil {
		return err
	}
	fn, err := g.handlerFor(cmd.Kind)
	if err != nil {
		return err
	}
	if err := g.recordDedup(cmd); err != nil {
		return err
	}
	return fn(ctx, cmd)
}

func (g *IngressGate) authorize(cmd pluginapi.IngressCommand) error {
	if len(g.allowedUsers) == 0 || !g.allowedUsers[cmd.ExternalUserID] {
		return fmt.Errorf("%w: %q", ErrIngressUnauthorizedUser, cmd.ExternalUserID)
	}
	if g.allowedChannelID == "" || cmd.ChannelID != g.allowedChannelID {
		return fmt.Errorf("%w: %q", ErrIngressUnauthorizedChannel, cmd.ChannelID)
	}
	if cmd.Kind == pluginapi.IngressKindDecision {
		if !g.allowRemoteDecisions || len(g.allowedUsers) != 1 || (g.requirePrivateChatForDecisions && cmd.ChatType != "private") {
			return fmt.Errorf("%w: requires allow_remote_decisions=true, single allowed user, and private chat", ErrIngressDecisionForbidden)
		}
	}
	return nil
}

func (g *IngressGate) handlerFor(kind string) (func(context.Context, pluginapi.IngressCommand) error, error) {
	var fn func(context.Context, pluginapi.IngressCommand) error
	switch kind {
	case pluginapi.IngressKindSignal:
		fn = g.handler.OnSignal
	case pluginapi.IngressKindPrompt:
		fn = g.handler.OnPrompt
	case pluginapi.IngressKindReply:
		fn = g.handler.OnReply
	case pluginapi.IngressKindCommand:
		fn = g.handler.OnCommand
	case pluginapi.IngressKindDecision:
		fn = g.handler.OnDecision
	}
	if fn == nil {
		return nil, fmt.Errorf("%w: %s", ErrIngressHandlerMissing, kind)
	}
	return fn, nil
}

func (g *IngressGate) recordDedup(cmd pluginapi.IngressCommand) error {
	updKey := ingressUpdateKey{sourcePlugin: cmd.SourcePlugin, updateID: cmd.UpdateID}
	decKey := ingressDecisionKey{reviewID: cmd.ReviewID, rev: cmd.Rev}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seenUpdates.contains(updKey) {
		return fmt.Errorf("%w: update %s/%s", ErrIngressReplay, cmd.SourcePlugin, cmd.UpdateID)
	}
	if cmd.Kind == pluginapi.IngressKindDecision && g.seenDecisions.contains(decKey) {
		return fmt.Errorf("%w: decision review=%d rev=%d", ErrIngressReplay, cmd.ReviewID, cmd.Rev)
	}
	g.seenUpdates.add(updKey)
	if cmd.Kind == pluginapi.IngressKindDecision {
		g.seenDecisions.add(decKey)
	}
	return nil
}

func sanitizeIngressCommand(cmd pluginapi.IngressCommand) pluginapi.IngressCommand {
	stripTrim := func(s string) string {
		clean, _ := security.StripIngressUnicode(s)
		return strings.TrimSpace(clean)
	}
	cleanText, _ := security.StripIngressUnicode(cmd.Text)
	cmd.Kind = stripTrim(cmd.Kind)
	cmd.SourcePlugin = stripTrim(cmd.SourcePlugin)
	cmd.UpdateID = stripTrim(cmd.UpdateID)
	cmd.ExternalUserID = stripTrim(cmd.ExternalUserID)
	cmd.ChannelID = stripTrim(cmd.ChannelID)
	cmd.ChatType = stripTrim(cmd.ChatType)
	cmd.TaskKey = stripTrim(cmd.TaskKey)
	cmd.QuestionID = stripTrim(cmd.QuestionID)
	cmd.Action = stripTrim(cmd.Action)
	cmd.Text = cleanText
	return cmd
}

func checkInboundNoSecrets(ctx context.Context, cmd pluginapi.IngressCommand) error {
	fields := []string{cmd.Text, cmd.Action, cmd.TaskKey, cmd.QuestionID}
	for _, field := range fields {
		if strings.TrimSpace(field) == "" {
			continue
		}
		hasSecrets, findings, err := security.HasSecrets(ctx, field)
		if err != nil {
			return fmt.Errorf("%w: secret detector unavailable: %w", ErrIngressSecretBlocked, err)
		}
		if hasSecrets {
			return fmt.Errorf("%w: detected %s", ErrIngressSecretBlocked, security.FormatRuleIDs(findings))
		}
	}
	return nil
}
