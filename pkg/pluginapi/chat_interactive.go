package pluginapi

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// CapabilityChatInteractive exposes a transport-agnostic interactive chat surface (ADR-0067).
	CapabilityChatInteractive Capability = "chat.interactive"

	// Transport-agnostic JSON-RPC 2.0 method names for chat.interactive plugins.
	MethodChatPollOnce    = "chat/poll_once"
	MethodChatReply       = "chat/reply"
	MethodChatEditMessage = "chat/edit_message"
	MethodChatTyping      = "chat/typing"
	MethodChatAckAction   = "chat/ack_action"

	// DefaultChatTypingAction is the canonical default indicator for chat/typing.
	DefaultChatTypingAction = "typing"

	// Canonical remote decision values for ChatInboundEvent when Kind == ChatEventKindDecision.
	ChatDecisionApprove = "approve"
	ChatDecisionReturn  = "return"

	// DefaultMaxChatActionDataBytes is the default portable byte limit for ChatButton.ActionData.
	DefaultMaxChatActionDataBytes = 64
	// MaxChatActionDataBytes is the upper configurable byte bound for action payloads.
	MaxChatActionDataBytes = 256

	// Structural and safety bounds for chat.interactive payloads.
	MaxChatButtonLabelRunes = 64
	MaxChatButtonRows       = 10
	MaxChatButtonsPerRow    = 8
	MaxChatTotalButtons     = 40
	MaxChatIdentifierBytes  = 128
	MaxChatCommandBytes     = 64
	MaxChatCursorBytes      = 512
	MaxChatAckTextRunes     = 200
	MaxChatTextRunes        = 40000
	MaxChatPollTimeoutSec   = 60
	MaxChatPollLimit        = 100
)

// ErrInvalidChatInteractive indicates a chat.interactive contract or validation violation.
var ErrInvalidChatInteractive = errors.New("pluginapi: invalid chat interactive payload")

// ChatTextFormat identifies the semantic text format sent by Desk core to a chat plugin.
// Vendor-specific markup (such as HTML or platform block schemas) is intentionally forbidden.
type ChatTextFormat string

const (
	ChatFormatPlain    ChatTextFormat = "plain"
	ChatFormatMarkdown ChatTextFormat = "markdown"
)

// Normalized returns the effective text format, defaulting empty format to plain.
func (f ChatTextFormat) Normalized() ChatTextFormat {
	if f == "" {
		return ChatFormatPlain
	}
	return f
}

// Validate checks that f is empty, plain, or markdown.
func (f ChatTextFormat) Validate() error {
	switch f {
	case "", ChatFormatPlain, ChatFormatMarkdown:
		return nil
	default:
		return fmt.Errorf("%w: unsupported format %q (must be plain or markdown)", ErrInvalidChatInteractive, f)
	}
}

// ChatButtonStyle identifies the semantic visual emphasis of an interactive button.
type ChatButtonStyle string

const (
	ChatButtonStylePrimary   ChatButtonStyle = "primary"
	ChatButtonStyleSecondary ChatButtonStyle = "secondary"
	ChatButtonStyleDanger    ChatButtonStyle = "danger"
)

// Normalized returns the effective button style, defaulting empty style to secondary.
func (s ChatButtonStyle) Normalized() ChatButtonStyle {
	if s == "" {
		return ChatButtonStyleSecondary
	}
	return s
}

// Validate checks that s is empty, primary, secondary, or danger.
func (s ChatButtonStyle) Validate() error {
	switch s {
	case "", ChatButtonStylePrimary, ChatButtonStyleSecondary, ChatButtonStyleDanger:
		return nil
	default:
		return fmt.Errorf("%w: unsupported button style %q", ErrInvalidChatInteractive, s)
	}
}

// ChatButton describes one transport-agnostic interactive action button.
type ChatButton struct {
	Label      string          `json:"label"`
	ActionData string          `json:"action_data"`
	Style      ChatButtonStyle `json:"style,omitempty"`
}

// ChatButtonRow is a horizontal row of interactive buttons.
type ChatButtonRow = []ChatButton

// Validate checks structural and safety invariants using DefaultMaxChatActionDataBytes (64 bytes).
func (b ChatButton) Validate() error {
	return b.ValidateWithMaxActionBytes(DefaultMaxChatActionDataBytes)
}

// ValidateWithMaxActionBytes checks button invariants with a caller-specified ActionData byte cap.
// A non-positive maxActionBytes defaults to DefaultMaxChatActionDataBytes.
func (b ChatButton) ValidateWithMaxActionBytes(maxActionBytes int) error {
	if maxActionBytes <= 0 {
		maxActionBytes = DefaultMaxChatActionDataBytes
	}
	if maxActionBytes > MaxChatActionDataBytes {
		return fmt.Errorf("%w: max action_data bytes %d exceeds limit %d", ErrInvalidChatInteractive, maxActionBytes, MaxChatActionDataBytes)
	}
	if err := validateChatSingleLine("button label", b.Label, MaxChatButtonLabelRunes, true); err != nil {
		return err
	}
	if strings.TrimSpace(b.ActionData) == "" {
		return fmt.Errorf("%w: button action_data is required", ErrInvalidChatInteractive)
	}
	if !utf8.ValidString(b.ActionData) || hasControlChar(b.ActionData) {
		return fmt.Errorf("%w: button action_data must be valid UTF-8 without control characters", ErrInvalidChatInteractive)
	}
	if len(b.ActionData) > maxActionBytes {
		return fmt.Errorf("%w: button action_data exceeds %d bytes (%d)", ErrInvalidChatInteractive, maxActionBytes, len(b.ActionData))
	}
	return b.Style.Validate()
}

// ValidateChatButtons validates a 2D button grid using maxActionBytes (defaulting to 64 bytes).
func ValidateChatButtons(rows [][]ChatButton, maxActionBytes int) error {
	if len(rows) > MaxChatButtonRows {
		return fmt.Errorf("%w: too many button rows (%d > %d)", ErrInvalidChatInteractive, len(rows), MaxChatButtonRows)
	}
	total := 0
	for rIdx, row := range rows {
		if len(row) == 0 {
			return fmt.Errorf("%w: button row %d must not be empty", ErrInvalidChatInteractive, rIdx)
		}
		if len(row) > MaxChatButtonsPerRow {
			return fmt.Errorf("%w: button row %d exceeds %d buttons", ErrInvalidChatInteractive, rIdx, MaxChatButtonsPerRow)
		}
		for cIdx, btn := range row {
			if err := btn.ValidateWithMaxActionBytes(maxActionBytes); err != nil {
				return fmt.Errorf("button[%d][%d]: %w", rIdx, cIdx, err)
			}
			total++
		}
	}
	if total > MaxChatTotalButtons {
		return fmt.Errorf("%w: total buttons %d exceeds limit %d", ErrInvalidChatInteractive, total, MaxChatTotalButtons)
	}
	return nil
}

// ChatReplyParams is the JSON-RPC request payload for chat/reply.
type ChatReplyParams struct {
	ChannelID         string         `json:"channel_id"`
	ThreadID          string         `json:"thread_id,omitempty"`
	ReplyToMessageID  string         `json:"reply_to_message_id,omitempty"`
	Text              string         `json:"text"`
	Format            ChatTextFormat `json:"format,omitempty"`
	Buttons           [][]ChatButton `json:"buttons,omitempty"`
	AwaitingInputKind string         `json:"awaiting_input_kind,omitempty"`
	CorrelationID     string         `json:"correlation_id,omitempty"`
	ReviewID          string         `json:"review_id,omitempty"`
	Rev               int64          `json:"rev,omitempty"`
}

// Validate checks structural and safety invariants for chat/reply.
func (p ChatReplyParams) Validate() error {
	if err := validateChatIDs(
		chatIDField{"channel_id", p.ChannelID, true},
		chatIDField{"thread_id", p.ThreadID, false},
		chatIDField{"reply_to_message_id", p.ReplyToMessageID, false},
		chatIDField{"awaiting_input_kind", p.AwaitingInputKind, false},
		chatIDField{"correlation_id", p.CorrelationID, false},
		chatIDField{"review_id", p.ReviewID, false},
	); err != nil {
		return err
	}
	if p.Rev < 0 {
		return fmt.Errorf("%w: rev must be non-negative", ErrInvalidChatInteractive)
	}
	if err := validateChatBodyText("text", p.Text, true); err != nil {
		return err
	}
	if err := p.Format.Validate(); err != nil {
		return err
	}
	return ValidateChatButtons(p.Buttons, DefaultMaxChatActionDataBytes)
}

// ChatReplyResult is the JSON-RPC response payload for chat/reply.
type ChatReplyResult struct {
	MessageID string `json:"message_id"`
	Delivered bool   `json:"delivered"`
}

// Validate checks structural invariants for a chat/reply result.
func (r ChatReplyResult) Validate() error {
	return validateChatIdentifier("message_id", r.MessageID, r.Delivered)
}

// ChatEditMessageParams is the JSON-RPC request payload for chat/edit_message.
type ChatEditMessageParams struct {
	ChannelID string         `json:"channel_id"`
	MessageID string         `json:"message_id"`
	Text      string         `json:"text"`
	Format    ChatTextFormat `json:"format,omitempty"`
	Buttons   [][]ChatButton `json:"buttons,omitempty"`
}

// Validate checks structural and safety invariants for chat/edit_message.
func (p ChatEditMessageParams) Validate() error {
	if err := validateChatIDs(
		chatIDField{"channel_id", p.ChannelID, true},
		chatIDField{"message_id", p.MessageID, true},
	); err != nil {
		return err
	}
	if err := validateChatBodyText("text", p.Text, true); err != nil {
		return err
	}
	if err := p.Format.Validate(); err != nil {
		return err
	}
	return ValidateChatButtons(p.Buttons, DefaultMaxChatActionDataBytes)
}

// ChatEditMessageResult is the JSON-RPC response payload for chat/edit_message.
type ChatEditMessageResult struct {
	MessageID string `json:"message_id"`
	Edited    bool   `json:"edited"`
}

// Validate checks structural invariants for a chat/edit_message result.
func (r ChatEditMessageResult) Validate() error {
	return validateChatIdentifier("message_id", r.MessageID, r.Edited)
}

// ChatTypingParams is the JSON-RPC request payload for chat/typing.
type ChatTypingParams struct {
	ChannelID string `json:"channel_id"`
	Action    string `json:"action,omitempty"`
}

// EffectiveAction returns the normalized typing action, defaulting to "typing".
func (p ChatTypingParams) EffectiveAction() string {
	if strings.TrimSpace(p.Action) == "" {
		return DefaultChatTypingAction
	}
	return strings.TrimSpace(p.Action)
}

// Validate checks structural invariants for chat/typing.
func (p ChatTypingParams) Validate() error {
	if err := validateChatIdentifier("channel_id", p.ChannelID, true); err != nil {
		return err
	}
	if p.Action != "" && p.Action != DefaultChatTypingAction {
		return fmt.Errorf("%w: unsupported typing action %q", ErrInvalidChatInteractive, p.Action)
	}
	return nil
}

// ChatTypingResult is the JSON-RPC response payload for chat/typing.
type ChatTypingResult struct {
	OK bool `json:"ok"`
}

// ChatAckActionParams is the JSON-RPC request payload for chat/ack_action.
type ChatAckActionParams struct {
	ActionEventID     string `json:"action_event_id"`
	MessageID         string `json:"message_id,omitempty"`
	DecisionKey       string `json:"decision_key,omitempty"`
	Accepted          bool   `json:"accepted"`
	AckText           string `json:"ack_text,omitempty"`
	AwaitingInputKind string `json:"awaiting_input_kind,omitempty"`
	ReviewID          string `json:"review_id,omitempty"`
	Rev               int64  `json:"rev,omitempty"`
}

// Validate checks structural and safety invariants for chat/ack_action.
func (p ChatAckActionParams) Validate() error {
	if err := validateChatIDs(
		chatIDField{"action_event_id", p.ActionEventID, true},
		chatIDField{"message_id", p.MessageID, false},
		chatIDField{"decision_key", p.DecisionKey, false},
		chatIDField{"awaiting_input_kind", p.AwaitingInputKind, false},
		chatIDField{"review_id", p.ReviewID, false},
	); err != nil {
		return err
	}
	if p.Rev < 0 {
		return fmt.Errorf("%w: rev must be non-negative", ErrInvalidChatInteractive)
	}
	return validateChatSingleLine("ack_text", p.AckText, MaxChatAckTextRunes, false)
}

// ChatAckActionResult is the JSON-RPC response payload for chat/ack_action.
type ChatAckActionResult struct {
	OK bool `json:"ok"`
}

// ChatChannelScope classifies whether a channel is private (1:1) or shared (group).
type ChatChannelScope string

const (
	ChatChannelScopePrivate ChatChannelScope = "private"
	ChatChannelScopeGroup   ChatChannelScope = "group"
)

// Validate checks that s is private or group.
func (s ChatChannelScope) Validate() error {
	switch s {
	case ChatChannelScopePrivate, ChatChannelScopeGroup:
		return nil
	default:
		return fmt.Errorf("%w: unsupported channel_scope %q (must be private or group)", ErrInvalidChatInteractive, s)
	}
}

// ChatInboundEventKind enumerates transport-agnostic inbound event categories.
type ChatInboundEventKind string

const (
	ChatEventKindMessage  ChatInboundEventKind = "message"
	ChatEventKindCommand  ChatInboundEventKind = "command"
	ChatEventKindAction   ChatInboundEventKind = "action"
	ChatEventKindReply    ChatInboundEventKind = "reply"
	ChatEventKindDecision ChatInboundEventKind = "decision"
	ChatEventKindInput    ChatInboundEventKind = "input"
)

// IsValidChatEventKind reports whether k is one of the canonical chat.interactive event kinds.
func IsValidChatEventKind(k ChatInboundEventKind) bool {
	switch k {
	case ChatEventKindMessage, ChatEventKindCommand, ChatEventKindAction,
		ChatEventKindReply, ChatEventKindDecision, ChatEventKindInput:
		return true
	default:
		return false
	}
}

// ChatPollOnceParams is the JSON-RPC request payload for chat/poll_once.
type ChatPollOnceParams struct {
	Cursor         string `json:"cursor,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// Validate checks bounds and formatting for chat/poll_once parameters.
func (p ChatPollOnceParams) Validate() error {
	if err := validateChatCursor("cursor", p.Cursor); err != nil {
		return err
	}
	if p.TimeoutSeconds < 0 || p.TimeoutSeconds > MaxChatPollTimeoutSec {
		return fmt.Errorf("%w: timeout_seconds %d out of range [0..%d]", ErrInvalidChatInteractive, p.TimeoutSeconds, MaxChatPollTimeoutSec)
	}
	if p.Limit < 0 || p.Limit > MaxChatPollLimit {
		return fmt.Errorf("%w: limit %d out of range [0..%d]", ErrInvalidChatInteractive, p.Limit, MaxChatPollLimit)
	}
	return nil
}

// ChatInboundEvent represents one normalized, transport-agnostic inbound chat event.
type ChatInboundEvent struct {
	Kind             ChatInboundEventKind `json:"kind"`
	EventID          string               `json:"event_id"`
	MessageID        string               `json:"message_id,omitempty"`
	ReplyToMessageID string               `json:"reply_to_message_id,omitempty"`
	UserID           string               `json:"user_id"`
	ChannelID        string               `json:"channel_id"`
	ChannelScope     ChatChannelScope     `json:"channel_scope"`
	Command          string               `json:"command,omitempty"`
	ActionData       string               `json:"action_data,omitempty"`
	ActionEventID    string               `json:"action_event_id,omitempty"`
	TaskKey          string               `json:"task_key,omitempty"`
	QuestionID       string               `json:"question_id,omitempty"`
	ReviewID         string               `json:"review_id,omitempty"`
	Rev              int64                `json:"rev,omitempty"`
	Decision         string               `json:"decision,omitempty"`
	Text             string               `json:"text,omitempty"`
	OccurredAt       time.Time            `json:"occurred_at,omitempty"`
}

// Validate checks structural, scope, and kind-specific invariants on an inbound event.
func (e ChatInboundEvent) Validate() error {
	if !IsValidChatEventKind(e.Kind) {
		return fmt.Errorf("%w: unsupported inbound event kind %q", ErrInvalidChatInteractive, e.Kind)
	}
	if err := e.validateCommonFields(); err != nil {
		return err
	}
	return e.validateKindFields()
}

func (e ChatInboundEvent) validateCommonFields() error {
	if err := validateChatIDs(
		chatIDField{"event_id", e.EventID, true},
		chatIDField{"user_id", e.UserID, true},
		chatIDField{"channel_id", e.ChannelID, true},
		chatIDField{"message_id", e.MessageID, false},
		chatIDField{"reply_to_message_id", e.ReplyToMessageID, false},
		chatIDField{"action_event_id", e.ActionEventID, false},
		chatIDField{"task_key", e.TaskKey, false},
		chatIDField{"question_id", e.QuestionID, false},
		chatIDField{"review_id", e.ReviewID, false},
	); err != nil {
		return err
	}
	if err := e.ChannelScope.Validate(); err != nil {
		return err
	}
	if e.Rev < 0 {
		return fmt.Errorf("%w: rev must be non-negative", ErrInvalidChatInteractive)
	}
	if e.Command != "" && (len(e.Command) > MaxChatCommandBytes || !utf8.ValidString(e.Command) || hasControlChar(e.Command) || strings.ContainsAny(e.Command, " \t")) {
		return fmt.Errorf("%w: invalid command %q", ErrInvalidChatInteractive, e.Command)
	}
	if e.ActionData != "" && (len(e.ActionData) > MaxChatActionDataBytes || !utf8.ValidString(e.ActionData) || hasControlChar(e.ActionData)) {
		return fmt.Errorf("%w: invalid action_data", ErrInvalidChatInteractive)
	}
	if e.Decision != "" && e.Decision != ChatDecisionApprove && e.Decision != ChatDecisionReturn {
		return fmt.Errorf("%w: unsupported decision %q", ErrInvalidChatInteractive, e.Decision)
	}
	return validateChatBodyText("text", e.Text, false)
}

func (e ChatInboundEvent) validateKindFields() error {
	switch e.Kind {
	case ChatEventKindCommand:
		if strings.TrimSpace(e.Command) == "" {
			return fmt.Errorf("%w: command is required for kind %q", ErrInvalidChatInteractive, e.Kind)
		}
	case ChatEventKindAction:
		if strings.TrimSpace(e.ActionData) == "" {
			return fmt.Errorf("%w: action_data is required for kind %q", ErrInvalidChatInteractive, e.Kind)
		}
	case ChatEventKindDecision:
		if e.Decision != ChatDecisionApprove && e.Decision != ChatDecisionReturn {
			return fmt.Errorf("%w: decision (approve|return) is required for kind %q", ErrInvalidChatInteractive, e.Kind)
		}
	case ChatEventKindMessage, ChatEventKindReply, ChatEventKindInput:
		if strings.TrimSpace(e.Text) == "" {
			return fmt.Errorf("%w: text is required for kind %q", ErrInvalidChatInteractive, e.Kind)
		}
	}
	return nil
}

// ChatPollOnceResult is the JSON-RPC response payload for chat/poll_once.
type ChatPollOnceResult struct {
	Events     []ChatInboundEvent `json:"events"`
	NextCursor string             `json:"next_cursor,omitempty"`
}

// Validate checks bounds and validates every inbound event in the poll batch.
func (r ChatPollOnceResult) Validate() error {
	if len(r.Events) > MaxChatPollLimit {
		return fmt.Errorf("%w: events count %d exceeds limit %d", ErrInvalidChatInteractive, len(r.Events), MaxChatPollLimit)
	}
	if err := validateChatCursor("next_cursor", r.NextCursor); err != nil {
		return err
	}
	for i, ev := range r.Events {
		if err := ev.Validate(); err != nil {
			return fmt.Errorf("events[%d]: %w", i, err)
		}
	}
	return nil
}

type chatIDField struct {
	name     string
	val      string
	required bool
}

func validateChatIDs(fields ...chatIDField) error {
	for _, f := range fields {
		if err := validateChatIdentifier(f.name, f.val, f.required); err != nil {
			return err
		}
	}
	return nil
}

func validateChatIdentifier(field, val string, required bool) error {
	if val == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ErrInvalidChatInteractive, field)
		}
		return nil
	}
	if strings.TrimSpace(val) == "" || len(val) > MaxChatIdentifierBytes || !utf8.ValidString(val) || hasControlChar(val) {
		return fmt.Errorf("%w: invalid %s", ErrInvalidChatInteractive, field)
	}
	return nil
}

func validateChatCursor(field, val string) error {
	if val != "" && (len(val) > MaxChatCursorBytes || !utf8.ValidString(val) || hasControlChar(val)) {
		return fmt.Errorf("%w: invalid %s", ErrInvalidChatInteractive, field)
	}
	return nil
}

func validateChatSingleLine(field, val string, maxRunes int, required bool) error {
	if val == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ErrInvalidChatInteractive, field)
		}
		return nil
	}
	if strings.TrimSpace(val) == "" || !utf8.ValidString(val) || hasControlChar(val) || utf8.RuneCountInString(val) > maxRunes {
		return fmt.Errorf("%w: invalid %s", ErrInvalidChatInteractive, field)
	}
	return nil
}

func validateChatBodyText(field, val string, required bool) error {
	if val == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ErrInvalidChatInteractive, field)
		}
		return nil
	}
	if (required && strings.TrimSpace(val) == "") || !utf8.ValidString(val) || hasDisallowedBodyControl(val) || utf8.RuneCountInString(val) > MaxChatTextRunes {
		return fmt.Errorf("%w: invalid %s", ErrInvalidChatInteractive, field)
	}
	return nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func hasDisallowedBodyControl(s string) bool {
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
