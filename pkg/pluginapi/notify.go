package pluginapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// NotifySchemaVersion is the canonical notify.v1 contract version (ADR-0064).
	NotifySchemaVersion = "notify.v1"

	// CapabilityNotifySend delivers redacted operational notifications to an external channel.
	CapabilityNotifySend Capability = "notify.send"

	// MethodNotifySend is the single JSON-RPC method defined by notify.v1.
	MethodNotifySend = "notify/send"

	MaxNotifyTitleRunes          = 256
	MaxNotifySummaryRunes        = 2048
	MaxNotifyDeepLinkBytes       = 512
	MaxNotifyAttributes          = 16
	MaxNotifyAttributeValueRunes = 256
	MaxNotifyDigestItems         = 32
)

var (
	// ErrInvalidNotifyEvent indicates a notify.v1 schema or redaction violation.
	ErrInvalidNotifyEvent = errors.New("pluginapi: invalid notify event")
	// ErrSurveillanceFieldForbidden indicates a field violates ADR-0048 No Human Surveillance.
	ErrSurveillanceFieldForbidden = errors.New("pluginapi: human surveillance field forbidden by ADR-0048")
)

// NotifyEventKind enumerates the closed set of ADR-0064 notify.v1 event kinds.
type NotifyEventKind string

const (
	NotifyEventDecisionBlocked     NotifyEventKind = "decision.blocked"
	NotifyEventScheduleDeadlockSCC NotifyEventKind = "schedule.deadlock_scc"
	NotifyEventBudgetAlert         NotifyEventKind = "budget.alert"
	NotifyEventShiftSummary        NotifyEventKind = "shift.summary"
)

// NotifyRedactionMode controls how much event text may cross the plugin IPC boundary.
type NotifyRedactionMode string

const (
	NotifyRedactionSummary      NotifyRedactionMode = "summary"
	NotifyRedactionMetadataOnly NotifyRedactionMode = "metadata_only"
)

// NotifyPriority identifies urgency aligned with coordinator EventPriority (P0..P3).
type NotifyPriority string

const (
	NotifyPriorityP0 NotifyPriority = "P0"
	NotifyPriorityP1 NotifyPriority = "P1"
	NotifyPriorityP2 NotifyPriority = "P2"
	NotifyPriorityP3 NotifyPriority = "P3"
)

// NotifyRiskLevel classifies operational risk for budget throttling.
type NotifyRiskLevel string

const (
	NotifyRiskLow    NotifyRiskLevel = "low"
	NotifyRiskMedium NotifyRiskLevel = "medium"
	NotifyRiskHigh   NotifyRiskLevel = "high"
)

// NotifyDigestItem summarizes one deferred low-risk notification attached to a digest delivery.
type NotifyDigestItem struct {
	Kind       NotifyEventKind `json:"kind"`
	Priority   NotifyPriority  `json:"priority"`
	TaskKey    string          `json:"task_key,omitempty"`
	DedupeKey  string          `json:"dedupe_key,omitempty"`
	Title      string          `json:"title,omitempty"`
	OccurredAt time.Time       `json:"occurred_at,omitempty"`
}

// NotifyEvent is the strict ADR-0048 / ADR-0064 notify.v1 wire payload.
// It intentionally excludes private visibility flags and all human surveillance fields.
type NotifyEvent struct {
	SchemaVersion string              `json:"schema_version"`
	EventID       string              `json:"event_id,omitempty"`
	Kind          NotifyEventKind     `json:"kind"`
	Priority      NotifyPriority      `json:"priority"`
	RiskLevel     NotifyRiskLevel     `json:"risk_level,omitempty"`
	RedactionMode NotifyRedactionMode `json:"redaction_mode"`
	ProjectID     string              `json:"project_id,omitempty"`
	TaskKey       string              `json:"task_key,omitempty"`
	DedupeKey     string              `json:"dedupe_key,omitempty"`
	StateDigest   string              `json:"state_digest,omitempty"`
	OccurredAt    time.Time           `json:"occurred_at"`
	Title         string              `json:"title,omitempty"`
	Summary       string              `json:"summary,omitempty"`
	DeepLink      string              `json:"deep_link,omitempty"`
	Attributes    map[string]string   `json:"attributes,omitempty"`
	DigestItems   []NotifyDigestItem  `json:"digest_items,omitempty"`
}

// NotifySendParams is the request payload for the notify/send JSON-RPC method.
type NotifySendParams struct {
	Event          NotifyEvent `json:"event"`
	IdempotencyKey string      `json:"idempotency_key,omitempty"`
	Channel        string      `json:"channel,omitempty"`
}

// NotifySendResult is the response payload returned by a notify.v1 plugin.
type NotifySendResult struct {
	Delivered         bool   `json:"delivered"`
	MessageID         string `json:"message_id,omitempty"`
	Provider          string `json:"provider,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

var (
	forbiddenExactKeys = map[string]struct{}{
		"operator":             {},
		"operator_id":          {},
		"operator_name":        {},
		"operator_email":       {},
		"reviewer":             {},
		"reviewer_id":          {},
		"reviewer_name":        {},
		"reviewer_email":       {},
		"user_id":              {},
		"username":             {},
		"user_email":           {},
		"human_id":             {},
		"actor_id":             {},
		"actor_email":          {},
		"assignee_email":       {},
		"author_email":         {},
		"cooldown_recommended": {},
		"oversight":            {},
	}

	forbiddenKeySubstrings = []string{
		"operator_id",
		"operator_speed",
		"operator_velocity",
		"operator_latency",
		"reviewer_id",
		"human_speed",
		"human_velocity",
		"human_latency",
		"median_review_sec",
		"review_sec",
		"review_duration",
		"review_time",
		"review_speed",
		"fast_streak",
		"rubber_stamp",
		"fatigue",
		"click_speed",
		"click_rate",
		"click_latency",
		"dwell_time",
		"keystroke",
		"mouse_",
		"surveillance",
		"attention_score",
		"focus_score",
	}

	forbiddenAttributeKeys = map[string]struct{}{
		"private":    {},
		"is_private": {},
		"secret":     {},
		"token":      {},
		"password":   {},
		"api_key":    {},
		"credential": {},
	}
)

// IsValidNotifyEventKind reports whether kind is in the closed notify.v1 event set.
func IsValidNotifyEventKind(kind NotifyEventKind) bool {
	switch kind {
	case NotifyEventDecisionBlocked, NotifyEventScheduleDeadlockSCC, NotifyEventBudgetAlert, NotifyEventShiftSummary:
		return true
	default:
		return false
	}
}

// IsValidNotifyRedactionMode reports whether mode is summary or metadata_only.
func IsValidNotifyRedactionMode(mode NotifyRedactionMode) bool {
	return mode == NotifyRedactionSummary || mode == NotifyRedactionMetadataOnly
}

// IsValidNotifyPriority reports whether p is one of P0..P3.
func IsValidNotifyPriority(p NotifyPriority) bool {
	switch p {
	case NotifyPriorityP0, NotifyPriorityP1, NotifyPriorityP2, NotifyPriorityP3:
		return true
	default:
		return false
	}
}

// IsValidNotifyRiskLevel reports whether r is low, medium, or high.
func IsValidNotifyRiskLevel(r NotifyRiskLevel) bool {
	switch r {
	case NotifyRiskLow, NotifyRiskMedium, NotifyRiskHigh:
		return true
	default:
		return false
	}
}

// IsForbiddenSurveillanceKey reports whether a JSON or attribute key violates ADR-0048
// by identifying a human operator or encoding human behavioral/speed/fatigue metrics.
func IsForbiddenSurveillanceKey(key string) bool {
	norm := strings.ToLower(strings.TrimSpace(key))
	if norm == "" {
		return false
	}
	if _, banned := forbiddenExactKeys[norm]; banned {
		return true
	}
	for _, sub := range forbiddenKeySubstrings {
		if strings.Contains(norm, sub) {
			return true
		}
	}
	return false
}

// ValidateNotifyJSONKeys recursively scans a JSON payload for any ADR-0048 forbidden key.
func ValidateNotifyJSONKeys(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return fmt.Errorf("%w: empty payload", ErrInvalidNotifyEvent)
	}
	var doc any
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return fmt.Errorf("%w: parse json: %w", ErrInvalidNotifyEvent, err)
	}
	return scanJSONValueKeys(doc)
}

func scanJSONValueKeys(v any) error {
	switch typed := v.(type) {
	case map[string]any:
		for k, child := range typed {
			if IsForbiddenSurveillanceKey(k) {
				return fmt.Errorf("%w: %w: %q", ErrInvalidNotifyEvent, ErrSurveillanceFieldForbidden, k)
			}
			if err := scanJSONValueKeys(child); err != nil {
				return err
			}
		}
	case []any:
		for _, elem := range typed {
			if err := scanJSONValueKeys(elem); err != nil {
				return err
			}
		}
	}
	return nil
}

// ParseNotifyEvent strictly decodes and validates a notify.v1 event JSON payload.
func ParseNotifyEvent(data []byte) (NotifyEvent, error) {
	if err := ValidateNotifyJSONKeys(data); err != nil {
		return NotifyEvent{}, err
	}
	var ev NotifyEvent
	if err := decodeStrictJSON(data, &ev); err != nil {
		return NotifyEvent{}, fmt.Errorf("%w: %w", ErrInvalidNotifyEvent, err)
	}
	if err := ev.Validate(); err != nil {
		return NotifyEvent{}, err
	}
	return ev, nil
}

// ParseNotifySendParams strictly decodes and validates notify/send request parameters.
func ParseNotifySendParams(data []byte) (NotifySendParams, error) {
	if err := ValidateNotifyJSONKeys(data); err != nil {
		return NotifySendParams{}, err
	}
	var params NotifySendParams
	if err := decodeStrictJSON(data, &params); err != nil {
		return NotifySendParams{}, fmt.Errorf("%w: %w", ErrInvalidNotifyEvent, err)
	}
	if err := params.Validate(); err != nil {
		return NotifySendParams{}, err
	}
	return params, nil
}

// ParseNotifySendResult strictly decodes and validates a notify/send response payload.
func ParseNotifySendResult(data []byte) (NotifySendResult, error) {
	var res NotifySendResult
	if err := decodeStrictJSON(data, &res); err != nil {
		return NotifySendResult{}, fmt.Errorf("%w: %w", ErrInvalidNotifyEvent, err)
	}
	if res.RetryAfterSeconds < 0 {
		return NotifySendResult{}, fmt.Errorf("%w: retry_after_seconds must be non-negative", ErrInvalidNotifyEvent)
	}
	if err := validateSingleLineField("message_id", res.MessageID, 256); err != nil {
		return NotifySendResult{}, err
	}
	if err := validateSingleLineField("provider", res.Provider, 128); err != nil {
		return NotifySendResult{}, err
	}
	return res, nil
}

// ApplyRedaction returns a deep copy of e normalized to the target NotifyRedactionMode.
// In metadata_only mode, free-text Title, Summary, Attributes, and DigestItems titles are stripped.
func (e NotifyEvent) ApplyRedaction(mode NotifyRedactionMode) (NotifyEvent, error) {
	if !IsValidNotifyRedactionMode(mode) {
		return NotifyEvent{}, fmt.Errorf("%w: unsupported redaction_mode %q", ErrInvalidNotifyEvent, mode)
	}
	out := e
	out.SchemaVersion = NotifySchemaVersion
	out.RedactionMode = mode
	out.Attributes = maps.Clone(e.Attributes)
	out.DigestItems = slices.Clone(e.DigestItems)
	if mode == NotifyRedactionMetadataOnly {
		out.Title = ""
		out.Summary = ""
		out.Attributes = nil
		for i := range out.DigestItems {
			out.DigestItems[i].Title = ""
		}
	}
	return out, nil
}

// Validate enforces the closed notify.v1 schema, redaction mode invariants, and ADR-0048 rules.
func (e NotifyEvent) Validate() error {
	if e.SchemaVersion != NotifySchemaVersion {
		return fmt.Errorf("%w: schema_version must be %q", ErrInvalidNotifyEvent, NotifySchemaVersion)
	}
	if !IsValidNotifyEventKind(e.Kind) {
		return fmt.Errorf("%w: unsupported event kind %q", ErrInvalidNotifyEvent, e.Kind)
	}
	if !IsValidNotifyPriority(e.Priority) {
		return fmt.Errorf("%w: unsupported priority %q", ErrInvalidNotifyEvent, e.Priority)
	}
	if e.RiskLevel != "" && !IsValidNotifyRiskLevel(e.RiskLevel) {
		return fmt.Errorf("%w: unsupported risk_level %q", ErrInvalidNotifyEvent, e.RiskLevel)
	}
	if !IsValidNotifyRedactionMode(e.RedactionMode) {
		return fmt.Errorf("%w: unsupported redaction_mode %q", ErrInvalidNotifyEvent, e.RedactionMode)
	}
	if e.OccurredAt.IsZero() {
		return fmt.Errorf("%w: occurred_at is required", ErrInvalidNotifyEvent)
	}
	if err := validateNotifyIdentifiers(e); err != nil {
		return err
	}
	if err := validateNotifyTextAndMode(e); err != nil {
		return err
	}
	if err := validateNotifyAttributes(e.Attributes, e.RedactionMode); err != nil {
		return err
	}
	return validateNotifyDigestItems(e.DigestItems, e.RedactionMode)
}

// Validate enforces structural and ADR-0048 invariants on NotifySendParams.
func (p NotifySendParams) Validate() error {
	if err := p.Event.Validate(); err != nil {
		return err
	}
	if err := validateSingleLineField("idempotency_key", p.IdempotencyKey, 128); err != nil {
		return err
	}
	if err := validateSingleLineField("channel", p.Channel, 128); err != nil {
		return err
	}
	return nil
}

func validateNotifyIdentifiers(e NotifyEvent) error {
	checks := []struct {
		name, val string
		maxRunes  int
	}{
		{"event_id", e.EventID, 128},
		{"project_id", e.ProjectID, 128},
		{"task_key", e.TaskKey, 64},
		{"dedupe_key", e.DedupeKey, 128},
		{"state_digest", e.StateDigest, 128},
	}
	for _, c := range checks {
		if err := validateSingleLineField(c.name, c.val, c.maxRunes); err != nil {
			return err
		}
	}
	if e.DeepLink != "" {
		if len(e.DeepLink) > MaxNotifyDeepLinkBytes || strings.ContainsAny(e.DeepLink, "\r\n\x00 ") {
			return fmt.Errorf("%w: invalid deep_link", ErrInvalidNotifyEvent)
		}
		u, err := url.Parse(e.DeepLink)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return fmt.Errorf("%w: deep_link must be http/https without embedded credentials", ErrInvalidNotifyEvent)
		}
	}
	return nil
}

func validateNotifyTextAndMode(e NotifyEvent) error {
	if e.RedactionMode == NotifyRedactionMetadataOnly {
		if e.Title != "" || e.Summary != "" {
			return fmt.Errorf("%w: title and summary must be empty in metadata_only mode", ErrInvalidNotifyEvent)
		}
		return nil
	}
	if strings.TrimSpace(e.Title) == "" {
		return fmt.Errorf("%w: title is required in summary mode", ErrInvalidNotifyEvent)
	}
	if err := validateSingleLineField("title", e.Title, MaxNotifyTitleRunes); err != nil {
		return err
	}
	if strings.ContainsRune(e.Summary, '\x00') {
		return fmt.Errorf("%w: summary must not contain NUL byte", ErrInvalidNotifyEvent)
	}
	if utf8.RuneCountInString(e.Summary) > MaxNotifySummaryRunes {
		return fmt.Errorf("%w: summary exceeds %d runes", ErrInvalidNotifyEvent, MaxNotifySummaryRunes)
	}
	return nil
}

func validateNotifyAttributes(attrs map[string]string, mode NotifyRedactionMode) error {
	if len(attrs) == 0 {
		return nil
	}
	if mode == NotifyRedactionMetadataOnly {
		return fmt.Errorf("%w: attributes must be empty in metadata_only mode", ErrInvalidNotifyEvent)
	}
	if len(attrs) > MaxNotifyAttributes {
		return fmt.Errorf("%w: too many attributes (%d > %d)", ErrInvalidNotifyEvent, len(attrs), MaxNotifyAttributes)
	}
	for k, v := range attrs {
		if IsForbiddenSurveillanceKey(k) {
			return fmt.Errorf("%w: %w: attribute %q", ErrInvalidNotifyEvent, ErrSurveillanceFieldForbidden, k)
		}
		if _, banned := forbiddenAttributeKeys[strings.ToLower(strings.TrimSpace(k))]; banned {
			return fmt.Errorf("%w: forbidden attribute key %q", ErrInvalidNotifyEvent, k)
		}
		if !configFieldRe.MatchString(k) {
			return fmt.Errorf("%w: invalid attribute key %q", ErrInvalidNotifyEvent, k)
		}
		if strings.ContainsRune(v, '\x00') || utf8.RuneCountInString(v) > MaxNotifyAttributeValueRunes {
			return fmt.Errorf("%w: invalid value for attribute %q", ErrInvalidNotifyEvent, k)
		}
	}
	return nil
}

func validateNotifyDigestItems(items []NotifyDigestItem, mode NotifyRedactionMode) error {
	if len(items) > MaxNotifyDigestItems {
		return fmt.Errorf("%w: too many digest_items (%d > %d)", ErrInvalidNotifyEvent, len(items), MaxNotifyDigestItems)
	}
	for i, item := range items {
		if !IsValidNotifyEventKind(item.Kind) {
			return fmt.Errorf("%w: digest_items[%d] unsupported kind %q", ErrInvalidNotifyEvent, i, item.Kind)
		}
		if !IsValidNotifyPriority(item.Priority) {
			return fmt.Errorf("%w: digest_items[%d] unsupported priority %q", ErrInvalidNotifyEvent, i, item.Priority)
		}
		if err := validateSingleLineField("digest_items.task_key", item.TaskKey, 64); err != nil {
			return err
		}
		if err := validateSingleLineField("digest_items.dedupe_key", item.DedupeKey, 128); err != nil {
			return err
		}
		if mode == NotifyRedactionMetadataOnly && item.Title != "" {
			return fmt.Errorf("%w: digest_items[%d] title must be empty in metadata_only mode", ErrInvalidNotifyEvent, i)
		}
		if err := validateSingleLineField("digest_items.title", item.Title, MaxNotifyTitleRunes); err != nil {
			return err
		}
	}
	return nil
}

func validateSingleLineField(name, val string, maxRunes int) error {
	if val == "" {
		return nil
	}
	if strings.ContainsAny(val, "\r\n\x00") {
		return fmt.Errorf("%w: %s must be single-line without control characters", ErrInvalidNotifyEvent, name)
	}
	if utf8.RuneCountInString(val) > maxRunes {
		return fmt.Errorf("%w: %s exceeds %d runes", ErrInvalidNotifyEvent, name, maxRunes)
	}
	return nil
}
