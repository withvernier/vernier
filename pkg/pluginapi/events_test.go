package pluginapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func sampleEventEnvelope() EventEnvelope {
	return EventEnvelope{
		SchemaVersion: EventsSchemaVersion,
		EventID:       "evt-1001",
		Type:          "task.created",
		ProjectID:     "proj-vernier",
		TaskKey:       "VRN-1272",
		Part:          "R1",
		GateLevel:     "A0",
		Summary:       "Task VRN-1272 R1 started.",
		DeepLinkURI:   "vernier://tasks/VRN-1272",
		Timestamp:     "2026-12-26T16:52:34Z",
		ReviewID:      3294,
		Rev:           12521,
		Attributes: map[string]string{
			"stage":  "implementation",
			"branch": "work/vrn-1272-r1",
		},
	}
}

func TestEventCapabilitiesAndPrefixes(t *testing.T) {
	if err := ValidateCapability(CapabilityEventsSubscribe); err != nil {
		t.Fatalf("ValidateCapability(events.subscribe): %v", err)
	}
	if err := ValidateCapability(CapabilityIngressCommand); err != nil {
		t.Fatalf("ValidateCapability(ingress.command): %v", err)
	}
	m := Manifest{
		ManifestVersion: ManifestVersionV1,
		ID:              "vrn-plugin-telegram",
		Name:            "Telegram Bridge",
		Version:         "1.0.0",
		Capabilities:    []Capability{CapabilityEventsSubscribe, CapabilityIngressCommand},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate: %v", err)
	}

	validTypes := []string{
		"task.created", "run.started", "eval.passed", "review.requested",
		"merge.ready", "deadlock.detected", "ask.opened", "shift.ended", "signal.raised",
	}
	for _, typ := range validTypes {
		ev := sampleEventEnvelope()
		ev.Type = typ
		if err := ValidateEventEnvelope(ev); err != nil {
			t.Fatalf("ValidateEventEnvelope(%q): %v", typ, err)
		}
	}
}

func TestValidateEventEnvelopeRejectsInvalidAndADR0048(t *testing.T) {
	badCases := []struct {
		name   string
		mutate func(*EventEnvelope)
	}{
		{"wrong schema_version", func(e *EventEnvelope) { e.SchemaVersion = "events.v2" }},
		{"empty event_id", func(e *EventEnvelope) { e.EventID = "   " }},
		{"unknown prefix", func(e *EventEnvelope) { e.Type = "custom.ping" }},
		{"empty suffix", func(e *EventEnvelope) { e.Type = "task." }},
		{"wildcard in type", func(e *EventEnvelope) { e.Type = "task.*" }},
		{"negative review_id", func(e *EventEnvelope) { e.ReviewID = -1 }},
		{"negative rev", func(e *EventEnvelope) { e.Rev = -5 }},
		{"invalid timestamp", func(e *EventEnvelope) { e.Timestamp = "not-a-time" }},
		{"nul in summary", func(e *EventEnvelope) { e.Summary = "ok\x00bad" }},
		{"oversized summary", func(e *EventEnvelope) { e.Summary = strings.Repeat("a", MaxEventSummaryRunes+1) }},
		{"bad deep_link_uri scheme", func(e *EventEnvelope) { e.DeepLinkURI = "javascript:alert(1)" }},
		{"deep_link_uri credentials", func(e *EventEnvelope) { e.DeepLinkURI = "https://u:p@desk.local/t" }},
		{"private attr", func(e *EventEnvelope) { e.Attributes = map[string]string{"private": "true"} }},
		{"invalid attr key", func(e *EventEnvelope) { e.Attributes = map[string]string{"Bad-Key": "1"} }},
		{"nul in attr value", func(e *EventEnvelope) { e.Attributes = map[string]string{"stage": "a\x00b"} }},
	}
	for _, tc := range badCases {
		ev := sampleEventEnvelope()
		tc.mutate(&ev)
		if err := ValidateEventEnvelope(ev); !errors.Is(err, ErrInvalidEventEnvelope) {
			t.Fatalf("%s: got %v, want ErrInvalidEventEnvelope", tc.name, err)
		}
	}

	forbiddenKeys := []string{
		"operator_latency",
		"operator_latency_ms",
		"fatigue",
		"review_fatigue",
		"review_speed",
		"reading_time",
		"reading_time_sec",
		"click_count",
		"operator_id",
		"reviewer_id",
	}
	for _, key := range forbiddenKeys {
		ev := sampleEventEnvelope()
		ev.Attributes = map[string]string{key: "42"}
		err := ValidateEventEnvelope(ev)
		if !errors.Is(err, ErrInvalidEventEnvelope) || !errors.Is(err, ErrSurveillanceFieldForbidden) {
			t.Fatalf("forbidden attribute %q: got %v, want ErrInvalidEventEnvelope + ErrSurveillanceFieldForbidden", key, err)
		}
	}

	raw, err := json.Marshal(EventDeliverParams{Event: sampleEventEnvelope()})
	if err != nil {
		t.Fatalf("marshal EventDeliverParams: %v", err)
	}
	if parsed, err := ParseEventDeliverParams(raw); err != nil || parsed.Event.EventID != "evt-1001" {
		t.Fatalf("ParseEventDeliverParams valid = (%+v, %v)", parsed, err)
	}
}

func TestMatchEventFilter(t *testing.T) {
	cases := []struct {
		pattern   string
		eventType string
		want      bool
	}{
		{"*", "task.created", true},
		{"*", "merge.ready", true},
		{"task.*", "task.created", true},
		{"task.*", "task.part.done", true},
		{"task.*", "task.", false},
		{"task.*", "tasks.created", false},
		{"task.*", "merge.ready", false},
		{"task.created", "task.created", true},
		{"task.created", "task.updated", false},
		{"", "task.created", false},
		{"task.*", "", false},
		{"**", "task.created", false},
		{"task.*.*", "task.a.b", false},
		{"t*k.created", "task.created", false},
		{"task.* ", "task.created", false},
	}
	for _, tc := range cases {
		if got := MatchEventFilter(tc.pattern, tc.eventType); got != tc.want {
			t.Fatalf("MatchEventFilter(%q, %q) = %v, want %v", tc.pattern, tc.eventType, got, tc.want)
		}
	}
}

func TestValidateIngressCommandAllFiveKinds(t *testing.T) {
	validCommands := []IngressCommand{
		{
			Kind:           IngressKindSignal,
			SourcePlugin:   "vrn-plugin-telegram",
			UpdateID:       "upd-1",
			ExternalUserID: "user-1",
			ChannelID:      "chan-1",
			ChatType:       "private",
			Text:           "ci pipeline flaky",
		},
		{
			Kind:           IngressKindPrompt,
			SourcePlugin:   "vrn-plugin-telegram",
			UpdateID:       "upd-2",
			ExternalUserID: "user-1",
			ChannelID:      "chan-1",
			ChatType:       "private",
			TaskKey:        "VRN-1272",
			Text:           "Check status of R1",
		},
		{
			Kind:           IngressKindReply,
			SourcePlugin:   "vrn-plugin-telegram",
			UpdateID:       "upd-3",
			ExternalUserID: "user-1",
			ChannelID:      "chan-1",
			ChatType:       "private",
			QuestionID:     "ask-42",
			Text:           "Proceed with option A",
		},
		{
			Kind:           IngressKindCommand,
			SourcePlugin:   "vrn-plugin-telegram",
			UpdateID:       "upd-4",
			ExternalUserID: "user-1",
			ChannelID:      "chan-1",
			ChatType:       "private",
			Action:         "status",
		},
		{
			Kind:           IngressKindDecision,
			SourcePlugin:   "vrn-plugin-telegram",
			UpdateID:       "upd-5",
			ExternalUserID: "user-1",
			ChannelID:      "chan-1",
			ChatType:       "private",
			Action:         IngressDecisionApprove,
			ReviewID:       101,
			Rev:            55,
		},
		{
			Kind:           IngressKindDecision,
			SourcePlugin:   "vrn-plugin-telegram",
			UpdateID:       "upd-6",
			ExternalUserID: "user-1",
			ChannelID:      "chan-1",
			ChatType:       "private",
			Action:         IngressDecisionReturn,
			ReviewID:       102,
			Rev:            56,
			Text:           "Needs extra test",
		},
	}

	for _, cmd := range validCommands {
		if err := ValidateIngressCommand(cmd); err != nil {
			t.Fatalf("ValidateIngressCommand(%s/%s): %v", cmd.Kind, cmd.UpdateID, err)
		}
	}

	invalidCommands := []struct {
		name string
		cmd  IngressCommand
	}{
		{"unknown kind", IngressCommand{Kind: "exec", UpdateID: "u1", ExternalUserID: "usr1", Text: "hi"}},
		{"missing update_id", IngressCommand{Kind: IngressKindPrompt, ExternalUserID: "usr1", Text: "hi"}},
		{"missing external_user_id", IngressCommand{Kind: IngressKindPrompt, UpdateID: "u1", Text: "hi"}},
		{"signal missing text", IngressCommand{Kind: IngressKindSignal, UpdateID: "u1", ExternalUserID: "usr1"}},
		{"prompt missing text", IngressCommand{Kind: IngressKindPrompt, UpdateID: "u1", ExternalUserID: "usr1"}},
		{"reply missing question_id", IngressCommand{Kind: IngressKindReply, UpdateID: "u1", ExternalUserID: "usr1", Text: "yes"}},
		{"reply missing text", IngressCommand{Kind: IngressKindReply, UpdateID: "u1", ExternalUserID: "usr1", QuestionID: "q1"}},
		{"command missing action", IngressCommand{Kind: IngressKindCommand, UpdateID: "u1", ExternalUserID: "usr1"}},
		{"decision zero review_id", IngressCommand{Kind: IngressKindDecision, UpdateID: "u1", ExternalUserID: "usr1", Rev: 1, Action: "approve"}},
		{"decision zero rev", IngressCommand{Kind: IngressKindDecision, UpdateID: "u1", ExternalUserID: "usr1", ReviewID: 1, Action: "approve"}},
		{"decision invalid action", IngressCommand{Kind: IngressKindDecision, UpdateID: "u1", ExternalUserID: "usr1", ReviewID: 1, Rev: 1, Action: "merge"}},
		{"text exceeds 4000 runes", IngressCommand{Kind: IngressKindPrompt, UpdateID: "u1", ExternalUserID: "usr1", Text: strings.Repeat("x", MaxIngressTextRunes+1)}},
		{"text contains NUL", IngressCommand{Kind: IngressKindPrompt, UpdateID: "u1", ExternalUserID: "usr1", Text: "hello\x00world"}},
		{"update_id contains newline", IngressCommand{Kind: IngressKindCommand, UpdateID: "u1\nu2", ExternalUserID: "usr1", Action: "status"}},
	}
	for _, tc := range invalidCommands {
		if err := ValidateIngressCommand(tc.cmd); !errors.Is(err, ErrInvalidIngressCommand) {
			t.Fatalf("%s: got %v, want ErrInvalidIngressCommand", tc.name, err)
		}
	}
}
