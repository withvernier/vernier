package pluginapi

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// EventsSchemaVersion is the canonical events.v1 contract version (ADR-0064 Phase 5.1).
	EventsSchemaVersion = "events.v1"

	// CapabilityEventsSubscribe allows a plugin to receive filtered public event envelopes.
	CapabilityEventsSubscribe Capability = "events.subscribe"
	// CapabilityIngressCommand allows a plugin to submit inbound commands through IngressGate.
	CapabilityIngressCommand Capability = "ingress.command"

	// Event bus and ingress JSON-RPC method names.
	MethodEventsDeliver = "events/deliver"
	MethodIngressSubmit = "ingress/submit"

	// Canonical public event type prefixes.
	EventPrefixTask     = "task."
	EventPrefixRun      = "run."
	EventPrefixEval     = "eval."
	EventPrefixReview   = "review."
	EventPrefixMerge    = "merge."
	EventPrefixDeadlock = "deadlock."
	EventPrefixAsk      = "ask."
	EventPrefixShift    = "shift."
	EventPrefixSignal   = "signal."

	// Canonical ingress command kinds.
	IngressKindSignal   = "signal"
	IngressKindPrompt   = "prompt"
	IngressKindReply    = "reply"
	IngressKindCommand  = "command"
	IngressKindDecision = "decision"

	// Canonical decision actions permitted via remote ingress.
	IngressDecisionApprove = "approve"
	IngressDecisionReturn  = "return"

	MaxEventSummaryRunes        = 4000
	MaxEventAttributes          = 32
	MaxEventAttributeValueRunes = 512
	MaxEventDeepLinkBytes       = 512
	MaxIngressTextRunes         = 4000
)

var (
	// ErrInvalidEventEnvelope indicates an events.v1 envelope schema or ADR-0048 violation.
	ErrInvalidEventEnvelope = errors.New("pluginapi: invalid event envelope")
	// ErrInvalidIngressCommand indicates an ingress command validation violation.
	ErrInvalidIngressCommand = errors.New("pluginapi: invalid ingress command")

	canonicalEventPrefixes = []string{
		EventPrefixTask,
		EventPrefixRun,
		EventPrefixEval,
		EventPrefixReview,
		EventPrefixMerge,
		EventPrefixDeadlock,
		EventPrefixAsk,
		EventPrefixShift,
		EventPrefixSignal,
	}

	eventTypeRe = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z0-9][a-z0-9._-]{0,63}$`)

	extraSurveillanceSubstrings = []string{
		"reading_time",
		"click_count",
		"active_time",
		"idle_time",
		"typing_speed",
		"response_latency",
	}
)

// EventEnvelope is the canonical ADR-0064 events.v1 payload delivered to subscribed plugins.
// It strictly excludes private visibility flags and all ADR-0048 human surveillance fields.
type EventEnvelope struct {
	SchemaVersion string            `json:"schema_version"`
	EventID       string            `json:"event_id"`
	Type          string            `json:"type"`
	ProjectID     string            `json:"project_id,omitempty"`
	TaskKey       string            `json:"task_key,omitempty"`
	Part          string            `json:"part,omitempty"`
	GateLevel     string            `json:"gate_level,omitempty"`
	Summary       string            `json:"summary,omitempty"`
	DeepLinkURI   string            `json:"deep_link_uri,omitempty"`
	Timestamp     string            `json:"timestamp,omitempty"`
	ReviewID      int64             `json:"review_id,omitempty"`
	Rev           int64             `json:"rev,omitempty"`
	Attributes    map[string]string `json:"attributes,omitempty"`
}

// EventDeliverParams is the JSON-RPC request payload for events/deliver.
type EventDeliverParams struct {
	Event EventEnvelope `json:"event"`
}

// EventDeliverResult is the JSON-RPC response payload for events/deliver.
type EventDeliverResult struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

// IngressCommand represents an external command, reply, signal, prompt, or decision
// submitted by an ingress plugin for server-side allowlist and replay enforcement.
type IngressCommand struct {
	Kind           string `json:"kind"`
	SourcePlugin   string `json:"source_plugin"`
	UpdateID       string `json:"update_id"`
	ExternalUserID string `json:"external_user_id"`
	ChannelID      string `json:"channel_id"`
	ChatType       string `json:"chat_type,omitempty"`
	TaskKey        string `json:"task_key,omitempty"`
	QuestionID     string `json:"question_id,omitempty"`
	Action         string `json:"action,omitempty"`
	Text           string `json:"text,omitempty"`
	ReviewID       int64  `json:"review_id,omitempty"`
	Rev            int64  `json:"rev,omitempty"`
}

// Validate enforces events.v1 schema, canonical type prefix, and ADR-0048 invariants.
func (ev EventEnvelope) Validate() error {
	return ValidateEventEnvelope(ev)
}

// Validate enforces ingress command structural, kind-specific, and safety invariants.
func (cmd IngressCommand) Validate() error {
	return ValidateIngressCommand(cmd)
}

// IsAllowedEventType reports whether eventType has a canonical public event prefix
// and well-formed event type syntax.
func IsAllowedEventType(eventType string) bool {
	if !eventTypeRe.MatchString(eventType) {
		return false
	}
	for _, prefix := range canonicalEventPrefixes {
		if strings.HasPrefix(eventType, prefix) && len(eventType) > len(prefix) {
			return true
		}
	}
	return false
}

// IsValidIngressKind reports whether kind is one of the 5 canonical ingress kinds.
func IsValidIngressKind(kind string) bool {
	switch kind {
	case IngressKindSignal, IngressKindPrompt, IngressKindReply, IngressKindCommand, IngressKindDecision:
		return true
	default:
		return false
	}
}

// IsForbiddenEventSurveillanceKey reports whether key violates ADR-0048 No Human Surveillance.
func IsForbiddenEventSurveillanceKey(key string) bool {
	if IsForbiddenSurveillanceKey(key) {
		return true
	}
	norm := strings.ToLower(strings.TrimSpace(key))
	if norm == "" {
		return false
	}
	for _, sub := range extraSurveillanceSubstrings {
		if strings.Contains(norm, sub) {
			return true
		}
	}
	return false
}

// ValidateEventEnvelope validates an events.v1 EventEnvelope against schema version,
// canonical public event prefixes, field bounds, and ADR-0048 surveillance prohibitions.
func ValidateEventEnvelope(ev EventEnvelope) error {
	if ev.SchemaVersion != EventsSchemaVersion {
		return fmt.Errorf("%w: schema_version must be %q", ErrInvalidEventEnvelope, EventsSchemaVersion)
	}
	if strings.TrimSpace(ev.EventID) == "" {
		return fmt.Errorf("%w: event_id is required", ErrInvalidEventEnvelope)
	}
	if !IsAllowedEventType(ev.Type) {
		return fmt.Errorf("%w: unsupported or malformed event type %q", ErrInvalidEventEnvelope, ev.Type)
	}
	if ev.ReviewID < 0 || ev.Rev < 0 {
		return fmt.Errorf("%w: review_id and rev must be non-negative", ErrInvalidEventEnvelope)
	}
	if err := validateEventScalarFields(ev); err != nil {
		return err
	}
	return validateEventAttributes(ev.Attributes)
}

func validateEventScalarFields(ev EventEnvelope) error {
	singleLines := []struct {
		name, val string
		maxRunes  int
	}{
		{"event_id", ev.EventID, 128},
		{"project_id", ev.ProjectID, 128},
		{"task_key", ev.TaskKey, 64},
		{"part", ev.Part, 32},
		{"gate_level", ev.GateLevel, 32},
		{"timestamp", ev.Timestamp, 64},
	}
	for _, field := range singleLines {
		if err := validateCleanSingleLine(ErrInvalidEventEnvelope, field.name, field.val, field.maxRunes); err != nil {
			return err
		}
	}
	if ev.Timestamp != "" {
		if _, err := time.Parse(time.RFC3339Nano, ev.Timestamp); err != nil {
			return fmt.Errorf("%w: timestamp must be RFC3339: %w", ErrInvalidEventEnvelope, err)
		}
	}
	if !utf8.ValidString(ev.Summary) || strings.ContainsRune(ev.Summary, '\x00') {
		return fmt.Errorf("%w: summary must be valid UTF-8 without NUL", ErrInvalidEventEnvelope)
	}
	if utf8.RuneCountInString(ev.Summary) > MaxEventSummaryRunes {
		return fmt.Errorf("%w: summary exceeds %d runes", ErrInvalidEventEnvelope, MaxEventSummaryRunes)
	}
	if ev.DeepLinkURI != "" {
		if err := validateDeepLinkURI(ev.DeepLinkURI); err != nil {
			return err
		}
	}
	return nil
}

func validateDeepLinkURI(raw string) error {
	if len(raw) > MaxEventDeepLinkBytes || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\r\n\x00 ") {
		return fmt.Errorf("%w: invalid deep_link_uri", ErrInvalidEventEnvelope)
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return fmt.Errorf("%w: invalid deep_link_uri", ErrInvalidEventEnvelope)
	}
	switch u.Scheme {
	case "http", "https", "vernier":
		if u.Host == "" && u.Path == "" {
			return fmt.Errorf("%w: deep_link_uri missing target", ErrInvalidEventEnvelope)
		}
		return nil
	default:
		return fmt.Errorf("%w: deep_link_uri must use http, https, or vernier scheme", ErrInvalidEventEnvelope)
	}
}

func validateEventAttributes(attrs map[string]string) error {
	if len(attrs) == 0 {
		return nil
	}
	if len(attrs) > MaxEventAttributes {
		return fmt.Errorf("%w: too many attributes (%d > %d)", ErrInvalidEventEnvelope, len(attrs), MaxEventAttributes)
	}
	for k, v := range attrs {
		if IsForbiddenEventSurveillanceKey(k) {
			return fmt.Errorf("%w: %w: attribute %q", ErrInvalidEventEnvelope, ErrSurveillanceFieldForbidden, k)
		}
		if _, banned := forbiddenAttributeKeys[strings.ToLower(strings.TrimSpace(k))]; banned {
			return fmt.Errorf("%w: forbidden attribute key %q", ErrInvalidEventEnvelope, k)
		}
		if !configFieldRe.MatchString(k) {
			return fmt.Errorf("%w: invalid attribute key %q", ErrInvalidEventEnvelope, k)
		}
		if !utf8.ValidString(v) || strings.ContainsRune(v, '\x00') || utf8.RuneCountInString(v) > MaxEventAttributeValueRunes {
			return fmt.Errorf("%w: invalid value for attribute %q", ErrInvalidEventEnvelope, k)
		}
	}
	return nil
}

// MatchEventFilter checks whether eventType matches a safe glob pattern.
// Supported patterns: "*" (match any non-empty event type), "<prefix>.*" (prefix glob),
// and exact match. Arbitrary wildcard patterns are rejected fail-closed without regex.
func MatchEventFilter(pattern, eventType string) bool {
	if pattern == "" || eventType == "" {
		return false
	}
	if strings.ContainsAny(pattern, " \t\r\n\x00") || strings.ContainsAny(eventType, " \t\r\n\x00") {
		return false
	}
	if pattern == "*" {
		return true
	}
	if !strings.ContainsRune(pattern, '*') {
		return pattern == eventType
	}
	if strings.HasSuffix(pattern, ".*") && strings.Count(pattern, "*") == 1 && len(pattern) > 2 {
		prefix := pattern[:len(pattern)-1] // keeps trailing '.'
		return strings.HasPrefix(eventType, prefix) && len(eventType) > len(prefix)
	}
	return false
}

// ValidateIngressCommand validates kind, common identity/safety bounds, and kind-specific required fields.
func ValidateIngressCommand(cmd IngressCommand) error {
	if !IsValidIngressKind(cmd.Kind) {
		return fmt.Errorf("%w: unsupported kind %q", ErrInvalidIngressCommand, cmd.Kind)
	}
	if err := validateIngressCommonFields(cmd); err != nil {
		return err
	}
	return validateIngressKindFields(cmd)
}

func validateIngressCommonFields(cmd IngressCommand) error {
	if strings.TrimSpace(cmd.UpdateID) == "" {
		return fmt.Errorf("%w: update_id is required", ErrInvalidIngressCommand)
	}
	if strings.TrimSpace(cmd.ExternalUserID) == "" {
		return fmt.Errorf("%w: external_user_id is required", ErrInvalidIngressCommand)
	}
	if cmd.ReviewID < 0 || cmd.Rev < 0 {
		return fmt.Errorf("%w: review_id and rev must be non-negative", ErrInvalidIngressCommand)
	}
	singleLines := []struct {
		name, val string
		maxRunes  int
	}{
		{"source_plugin", cmd.SourcePlugin, 128},
		{"update_id", cmd.UpdateID, 128},
		{"external_user_id", cmd.ExternalUserID, 128},
		{"channel_id", cmd.ChannelID, 128},
		{"chat_type", cmd.ChatType, 32},
		{"task_key", cmd.TaskKey, 64},
		{"question_id", cmd.QuestionID, 128},
		{"action", cmd.Action, 64},
	}
	for _, field := range singleLines {
		if err := validateCleanSingleLine(ErrInvalidIngressCommand, field.name, field.val, field.maxRunes); err != nil {
			return err
		}
	}
	if !utf8.ValidString(cmd.Text) || strings.ContainsRune(cmd.Text, '\x00') {
		return fmt.Errorf("%w: text must be valid UTF-8 without NUL", ErrInvalidIngressCommand)
	}
	if utf8.RuneCountInString(cmd.Text) > MaxIngressTextRunes {
		return fmt.Errorf("%w: text exceeds %d runes", ErrInvalidIngressCommand, MaxIngressTextRunes)
	}
	return nil
}

func validateIngressKindFields(cmd IngressCommand) error {
	switch cmd.Kind {
	case IngressKindSignal, IngressKindPrompt:
		if strings.TrimSpace(cmd.Text) == "" {
			return fmt.Errorf("%w: %s requires non-empty text", ErrInvalidIngressCommand, cmd.Kind)
		}
	case IngressKindReply:
		if strings.TrimSpace(cmd.QuestionID) == "" {
			return fmt.Errorf("%w: reply requires question_id", ErrInvalidIngressCommand)
		}
		if strings.TrimSpace(cmd.Text) == "" {
			return fmt.Errorf("%w: reply requires non-empty text", ErrInvalidIngressCommand)
		}
	case IngressKindCommand:
		if strings.TrimSpace(cmd.Action) == "" {
			return fmt.Errorf("%w: command requires action", ErrInvalidIngressCommand)
		}
	case IngressKindDecision:
		if cmd.ReviewID <= 0 || cmd.Rev <= 0 {
			return fmt.Errorf("%w: decision requires review_id > 0 and rev > 0", ErrInvalidIngressCommand)
		}
		if cmd.Action != IngressDecisionApprove && cmd.Action != IngressDecisionReturn {
			return fmt.Errorf("%w: decision action must be %q or %q", ErrInvalidIngressCommand, IngressDecisionApprove, IngressDecisionReturn)
		}
	}
	return nil
}

// ParseEventDeliverParams strictly decodes and validates an events/deliver request payload.
func ParseEventDeliverParams(data []byte) (EventDeliverParams, error) {
	if err := ValidateNotifyJSONKeys(data); err != nil {
		return EventDeliverParams{}, fmt.Errorf("%w: %w", ErrInvalidEventEnvelope, err)
	}
	var params EventDeliverParams
	if err := decodeStrictJSON(data, &params); err != nil {
		return EventDeliverParams{}, fmt.Errorf("%w: %w", ErrInvalidEventEnvelope, err)
	}
	if err := ValidateEventEnvelope(params.Event); err != nil {
		return EventDeliverParams{}, err
	}
	return params, nil
}

func validateCleanSingleLine(baseErr error, name, val string, maxRunes int) error {
	if val == "" {
		return nil
	}
	if !utf8.ValidString(val) || strings.ContainsAny(val, "\r\n\x00") {
		return fmt.Errorf("%w: %s must be valid single-line UTF-8 without control characters", baseErr, name)
	}
	if utf8.RuneCountInString(val) > maxRunes {
		return fmt.Errorf("%w: %s exceeds %d runes", baseErr, name, maxRunes)
	}
	return nil
}
