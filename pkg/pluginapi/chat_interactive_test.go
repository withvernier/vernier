package pluginapi

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestChatInteractiveCapabilityAndManifest(t *testing.T) {
	if err := ValidateCapability(CapabilityChatInteractive); err != nil {
		t.Fatalf("ValidateCapability(chat.interactive): %v", err)
	}
	if CapabilityChatInteractive != "chat.interactive" {
		t.Fatalf("CapabilityChatInteractive = %q, want chat.interactive", CapabilityChatInteractive)
	}
	wantMethods := map[string]string{
		"poll_once":    MethodChatPollOnce,
		"reply":        MethodChatReply,
		"edit_message": MethodChatEditMessage,
		"typing":       MethodChatTyping,
		"ack_action":   MethodChatAckAction,
	}
	for suffix, got := range wantMethods {
		if got != "chat/"+suffix {
			t.Fatalf("method %s = %q, want chat/%s", suffix, got, suffix)
		}
	}

	m := Manifest{
		ManifestVersion: ManifestVersionV1,
		ID:              "vrn-plugin-chat-surface",
		Name:            "Generic Chat Surface",
		Version:         "1.0.0",
		Capabilities:    []Capability{CapabilityChatInteractive},
		MinProtocol:     ProtocolVersion,
		MaxProtocol:     ProtocolVersion,
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Manifest with chat.interactive failed validation: %v", err)
	}
}

func TestChatInteractiveZeroVendorLeakage(t *testing.T) {
	raw, err := os.ReadFile("chat_interactive.go")
	if err != nil {
		t.Fatalf("read chat_interactive.go: %v", err)
	}
	lower := strings.ToLower(string(raw))
	forbidden := []string{"telegram", "inlinekeyboard", "parse_mode", "bot_token", "<b>", "<i>", "<code>", "<pre>"}
	for _, token := range forbidden {
		if strings.Contains(lower, token) {
			t.Fatalf("chat_interactive.go must remain vendor-agnostic, found %q", token)
		}
	}
}

func TestChatButtonValidation(t *testing.T) {
	validButtons := []ChatButton{
		{Label: "Approve", ActionData: "dec:approve:42", Style: ChatButtonStylePrimary},
		{Label: "Details", ActionData: "view:42", Style: ChatButtonStyleSecondary},
		{Label: "Return", ActionData: "dec:return:42", Style: ChatButtonStyleDanger},
		{Label: "Default Style", ActionData: strings.Repeat("a", DefaultMaxChatActionDataBytes)},
	}
	for i, btn := range validButtons {
		if err := btn.Validate(); err != nil {
			t.Fatalf("validButtons[%d].Validate(): %v", i, err)
		}
	}
	if got := ChatButtonStyle("").Normalized(); got != ChatButtonStyleSecondary {
		t.Fatalf("empty ChatButtonStyle.Normalized() = %q, want secondary", got)
	}
	if got := ChatTextFormat("").Normalized(); got != ChatFormatPlain {
		t.Fatalf("empty ChatTextFormat.Normalized() = %q, want plain", got)
	}

	// Custom configurable ActionData bound.
	longBtn := ChatButton{Label: "Custom", ActionData: strings.Repeat("b", 128), Style: ChatButtonStylePrimary}
	if err := longBtn.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("64B default bound expected error for 128B action_data, got %v", err)
	}
	if err := longBtn.ValidateWithMaxActionBytes(128); err != nil {
		t.Fatalf("custom 128B bound should accept 128B action_data: %v", err)
	}
	if err := longBtn.ValidateWithMaxActionBytes(MaxChatActionDataBytes + 1); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("bound above MaxChatActionDataBytes should fail, got %v", err)
	}

	invalidButtons := []struct {
		name string
		btn  ChatButton
	}{
		{"empty label", ChatButton{Label: "", ActionData: "ok"}},
		{"whitespace label", ChatButton{Label: "   ", ActionData: "ok"}},
		{"label control char", ChatButton{Label: "Line1\nLine2", ActionData: "ok"}},
		{"label too long", ChatButton{Label: strings.Repeat("x", MaxChatButtonLabelRunes+1), ActionData: "ok"}},
		{"empty action_data", ChatButton{Label: "Go", ActionData: ""}},
		{"whitespace action_data", ChatButton{Label: "Go", ActionData: "  "}},
		{"action_data control char", ChatButton{Label: "Go", ActionData: "a\x00b"}},
		{"action_data exceeds 64B", ChatButton{Label: "Go", ActionData: strings.Repeat("z", DefaultMaxChatActionDataBytes+1)}},
		{"bad style", ChatButton{Label: "Go", ActionData: "ok", Style: "warning"}},
	}
	for _, tc := range invalidButtons {
		if err := tc.btn.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
			t.Fatalf("button %s: got %v, want ErrInvalidChatInteractive", tc.name, err)
		}
	}

	// Grid bounds.
	if err := ValidateChatButtons([][]ChatButton{{}}, DefaultMaxChatActionDataBytes); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("empty button row: got %v, want ErrInvalidChatInteractive", err)
	}
	tooManyRows := make([][]ChatButton, MaxChatButtonRows+1)
	for i := range tooManyRows {
		tooManyRows[i] = ChatButtonRow{{Label: "A", ActionData: "a"}}
	}
	if err := ValidateChatButtons(tooManyRows, DefaultMaxChatActionDataBytes); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("too many rows: got %v, want ErrInvalidChatInteractive", err)
	}
	wideRow := make([]ChatButton, MaxChatButtonsPerRow+1)
	for i := range wideRow {
		wideRow[i] = ChatButton{Label: "A", ActionData: "a"}
	}
	if err := ValidateChatButtons([][]ChatButton{wideRow}, DefaultMaxChatActionDataBytes); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("too many buttons in row: got %v, want ErrInvalidChatInteractive", err)
	}
	tooManyTotal := make([][]ChatButton, 6)
	for i := range tooManyTotal {
		row := make([]ChatButton, 7)
		for j := range row {
			row[j] = ChatButton{Label: "A", ActionData: "a"}
		}
		tooManyTotal[i] = row
	}
	if err := ValidateChatButtons(tooManyTotal, DefaultMaxChatActionDataBytes); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("too many total buttons (42 > 40): got %v, want ErrInvalidChatInteractive", err)
	}
}

func TestChatReplyAndEditValidation(t *testing.T) {
	reply := ChatReplyParams{
		ChannelID:         "chan-42",
		ThreadID:          "thread-7",
		ReplyToMessageID:  "msg-10",
		Text:              "**VRN-1362** ready for decision\n- R1 passed",
		Format:            ChatFormatMarkdown,
		Buttons:           [][]ChatButton{{{Label: "Approve", ActionData: "dec:approve:1", Style: ChatButtonStylePrimary}, {Label: "Return", ActionData: "dec:return:1", Style: ChatButtonStyleDanger}}},
		AwaitingInputKind: "return_reason",
		CorrelationID:     "corr-1",
		ReviewID:          "rev-99",
		Rev:               14094,
	}
	if err := reply.Validate(); err != nil {
		t.Fatalf("valid ChatReplyParams: %v", err)
	}

	raw, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("Marshal ChatReplyParams: %v", err)
	}
	var decoded ChatReplyParams
	if err := decodeStrictJSON(raw, &decoded); err != nil {
		t.Fatalf("decodeStrictJSON ChatReplyParams: %v", err)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("decoded ChatReplyParams.Validate: %v", err)
	}

	badReplies := []struct {
		name   string
		mutate func(*ChatReplyParams)
	}{
		{"missing channel_id", func(p *ChatReplyParams) { p.ChannelID = "" }},
		{"control char in thread_id", func(p *ChatReplyParams) { p.ThreadID = "t\n1" }},
		{"empty text", func(p *ChatReplyParams) { p.Text = "   " }},
		{"nul in text", func(p *ChatReplyParams) { p.Text = "hi\x00there" }},
		{"html format forbidden", func(p *ChatReplyParams) { p.Format = "html" }},
		{"negative rev", func(p *ChatReplyParams) { p.Rev = -1 }},
		{"bad button", func(p *ChatReplyParams) { p.Buttons = [][]ChatButton{{{Label: "", ActionData: "x"}}} }},
	}
	for _, tc := range badReplies {
		cand := reply
		tc.mutate(&cand)
		if err := cand.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
			t.Fatalf("reply %s: got %v, want ErrInvalidChatInteractive", tc.name, err)
		}
	}

	if err := (ChatReplyResult{MessageID: "msg-11", Delivered: true}).Validate(); err != nil {
		t.Fatalf("valid ChatReplyResult: %v", err)
	}
	if err := (ChatReplyResult{Delivered: false}).Validate(); err != nil {
		t.Fatalf("undelivered ChatReplyResult without id should be valid: %v", err)
	}
	if err := (ChatReplyResult{Delivered: true}).Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("delivered ChatReplyResult missing message_id: got %v", err)
	}

	edit := ChatEditMessageParams{
		ChannelID: "chan-42",
		MessageID: "msg-11",
		Text:      "Updated status",
		Format:    ChatFormatPlain,
		Buttons:   [][]ChatButton{{{Label: "Refresh", ActionData: "refresh:1"}}},
	}
	if err := edit.Validate(); err != nil {
		t.Fatalf("valid ChatEditMessageParams: %v", err)
	}
	editNoMsg := edit
	editNoMsg.MessageID = ""
	if err := editNoMsg.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("edit missing message_id: got %v", err)
	}
	editHTML := edit
	editHTML.Format = "HTML"
	if err := editHTML.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("edit with HTML format: got %v", err)
	}
	if err := (ChatEditMessageResult{MessageID: "msg-11", Edited: true}).Validate(); err != nil {
		t.Fatalf("valid ChatEditMessageResult: %v", err)
	}
	if err := (ChatEditMessageResult{Edited: true}).Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("edited result without message_id: got %v", err)
	}
}

func TestChatTypingAndAckActionValidation(t *testing.T) {
	typingDefault := ChatTypingParams{ChannelID: "chan-42"}
	if err := typingDefault.Validate(); err != nil {
		t.Fatalf("typing default Validate: %v", err)
	}
	if got := typingDefault.EffectiveAction(); got != DefaultChatTypingAction {
		t.Fatalf("EffectiveAction() = %q, want %q", got, DefaultChatTypingAction)
	}
	if err := (ChatTypingParams{ChannelID: "chan-42", Action: "typing"}).Validate(); err != nil {
		t.Fatalf("typing explicit Validate: %v", err)
	}
	if err := (ChatTypingParams{ChannelID: "", Action: "typing"}).Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("typing missing channel_id: got %v", err)
	}
	if err := (ChatTypingParams{ChannelID: "chan-42", Action: "upload_photo"}).Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("typing unsupported action: got %v", err)
	}

	ack := ChatAckActionParams{
		ActionEventID:     "act-99",
		MessageID:         "msg-11",
		DecisionKey:       "dec:42:1",
		Accepted:          true,
		AckText:           "Decision recorded",
		AwaitingInputKind: "return_reason",
		ReviewID:          "42",
		Rev:               10,
	}
	if err := ack.Validate(); err != nil {
		t.Fatalf("valid ChatAckActionParams: %v", err)
	}
	badAcks := []struct {
		name   string
		mutate func(*ChatAckActionParams)
	}{
		{"missing action_event_id", func(p *ChatAckActionParams) { p.ActionEventID = "" }},
		{"multiline ack_text", func(p *ChatAckActionParams) { p.AckText = "a\nb" }},
		{"oversized ack_text", func(p *ChatAckActionParams) { p.AckText = strings.Repeat("a", MaxChatAckTextRunes+1) }},
		{"negative rev", func(p *ChatAckActionParams) { p.Rev = -5 }},
	}
	for _, tc := range badAcks {
		cand := ack
		tc.mutate(&cand)
		if err := cand.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
			t.Fatalf("ack %s: got %v, want ErrInvalidChatInteractive", tc.name, err)
		}
	}
	if res := (ChatAckActionResult{OK: true}); !res.OK {
		t.Fatal("expected ChatAckActionResult.OK == true")
	}
}

func TestChatPollOnceAndInboundEventsValidation(t *testing.T) {
	pollReq := ChatPollOnceParams{Cursor: "cur-100", TimeoutSeconds: 25, Limit: 50}
	if err := pollReq.Validate(); err != nil {
		t.Fatalf("valid ChatPollOnceParams: %v", err)
	}
	for _, bad := range []ChatPollOnceParams{
		{Cursor: "bad\ncursor"},
		{Cursor: strings.Repeat("c", MaxChatCursorBytes+1)},
		{TimeoutSeconds: -1},
		{TimeoutSeconds: MaxChatPollTimeoutSec + 1},
		{Limit: -1},
		{Limit: MaxChatPollLimit + 1},
	} {
		if err := bad.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
			t.Fatalf("pollReq %+v: got %v, want ErrInvalidChatInteractive", bad, err)
		}
	}

	now := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)
	events := []ChatInboundEvent{
		{Kind: ChatEventKindMessage, EventID: "ev-1", MessageID: "m-1", UserID: "u-1", ChannelID: "c-1", ChannelScope: ChatChannelScopePrivate, Text: "status?", OccurredAt: now},
		{Kind: ChatEventKindCommand, EventID: "ev-2", MessageID: "m-2", UserID: "u-1", ChannelID: "c-1", ChannelScope: ChatChannelScopeGroup, Command: "merge", Text: "VRN-1362", OccurredAt: now},
		{Kind: ChatEventKindAction, EventID: "ev-3", MessageID: "m-3", UserID: "u-1", ChannelID: "c-1", ChannelScope: ChatChannelScopePrivate, ActionData: "wave:status", ActionEventID: "ae-3", OccurredAt: now},
		{Kind: ChatEventKindReply, EventID: "ev-4", MessageID: "m-4", ReplyToMessageID: "m-1", UserID: "u-1", ChannelID: "c-1", ChannelScope: ChatChannelScopePrivate, TaskKey: "VRN-1362", QuestionID: "q-1", Text: "Use option A", OccurredAt: now},
		{Kind: ChatEventKindDecision, EventID: "ev-5", MessageID: "m-5", UserID: "u-1", ChannelID: "c-1", ChannelScope: ChatChannelScopePrivate, ActionEventID: "ae-5", ReviewID: "3762", Rev: 14094, Decision: ChatDecisionApprove, OccurredAt: now},
		{Kind: ChatEventKindInput, EventID: "ev-6", MessageID: "m-6", UserID: "u-1", ChannelID: "c-1", ChannelScope: ChatChannelScopePrivate, ReviewID: "3762", Rev: 14094, Text: "Needs extra test coverage", OccurredAt: now},
	}
	res := ChatPollOnceResult{Events: events, NextCursor: "cur-106"}
	if err := res.Validate(); err != nil {
		t.Fatalf("valid ChatPollOnceResult: %v", err)
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("Marshal ChatPollOnceResult: %v", err)
	}
	var roundTrip ChatPollOnceResult
	if err := decodeStrictJSON(raw, &roundTrip); err != nil {
		t.Fatalf("decodeStrictJSON ChatPollOnceResult: %v", err)
	}
	if len(roundTrip.Events) != len(events) || roundTrip.NextCursor != "cur-106" {
		t.Fatalf("round-trip mismatch: %+v", roundTrip)
	}
	if err := roundTrip.Validate(); err != nil {
		t.Fatalf("roundTrip.Validate(): %v", err)
	}

	badEvents := []struct {
		name string
		ev   ChatInboundEvent
	}{
		{"unknown kind", ChatInboundEvent{Kind: "sticker", EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate}},
		{"missing event_id", ChatInboundEvent{Kind: ChatEventKindMessage, UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate, Text: "hi"}},
		{"missing user_id", ChatInboundEvent{Kind: ChatEventKindMessage, EventID: "e1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate, Text: "hi"}},
		{"missing channel_id", ChatInboundEvent{Kind: ChatEventKindMessage, EventID: "e1", UserID: "u1", ChannelScope: ChatChannelScopePrivate, Text: "hi"}},
		{"bad channel_scope", ChatInboundEvent{Kind: ChatEventKindMessage, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: "supergroup", Text: "hi"}},
		{"command missing command", ChatInboundEvent{Kind: ChatEventKindCommand, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate}},
		{"command with spaces", ChatInboundEvent{Kind: ChatEventKindCommand, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate, Command: "bad cmd"}},
		{"action missing action_data", ChatInboundEvent{Kind: ChatEventKindAction, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate}},
		{"decision invalid value", ChatInboundEvent{Kind: ChatEventKindDecision, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate, Decision: "merge_now"}},
		{"message missing text", ChatInboundEvent{Kind: ChatEventKindMessage, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate}},
		{"reply missing text", ChatInboundEvent{Kind: ChatEventKindReply, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate}},
		{"input missing text", ChatInboundEvent{Kind: ChatEventKindInput, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate}},
		{"negative rev", ChatInboundEvent{Kind: ChatEventKindMessage, EventID: "e1", UserID: "u1", ChannelID: "c1", ChannelScope: ChatChannelScopePrivate, Text: "hi", Rev: -1}},
	}
	for _, tc := range badEvents {
		if err := tc.ev.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
			t.Fatalf("event %s: got %v, want ErrInvalidChatInteractive", tc.name, err)
		}
	}

	oversized := ChatPollOnceResult{Events: make([]ChatInboundEvent, MaxChatPollLimit+1)}
	if err := oversized.Validate(); !errors.Is(err, ErrInvalidChatInteractive) {
		t.Fatalf("oversized poll batch: got %v, want ErrInvalidChatInteractive", err)
	}
}
