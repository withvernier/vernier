package pluginapi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func sampleNotifyEvent() NotifyEvent {
	return NotifyEvent{
		SchemaVersion: NotifySchemaVersion,
		EventID:       "evt-001",
		Kind:          NotifyEventDecisionBlocked,
		Priority:      NotifyPriorityP0,
		RiskLevel:     NotifyRiskHigh,
		RedactionMode: NotifyRedactionSummary,
		ProjectID:     "proj-vernier",
		TaskKey:       "VRN-1268",
		DedupeKey:     "decision:VRN-1268:R1",
		StateDigest:   "sha256:abc123",
		OccurredAt:    time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC),
		Title:         "Decision blocked by A0 gate",
		Summary:       "Required verification gate failed on tree_sha.",
		DeepLink:      "https://desk.example.internal/tasks/VRN-1268",
		Attributes: map[string]string{
			"gate_name":        "eval",
			"eval_failures":    "2",
			"tasks_completed":  "5",
			"budget_pct":       "15",
			"scc_size":         "0",
			"clean_streak":     "3",
			"shift_duration_s": "3600",
			"wave_id":          "wave-4",
		},
	}
}

func TestNotifyCapabilityAndEventKinds(t *testing.T) {
	if err := ValidateCapability(CapabilityNotifySend); err != nil {
		t.Fatalf("ValidateCapability(notify.send): %v", err)
	}
	m := Manifest{
		ManifestVersion: ManifestVersionV1,
		ID:              "vrn-plugin-notify-webhook",
		Name:            "Webhook Notifier",
		Version:         "1.0.0",
		Capabilities:    []Capability{CapabilityNotifySend},
		Permissions:     Permissions{Network: []string{"hooks.example.com:443"}},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("notify manifest Validate: %v", err)
	}

	validKinds := []NotifyEventKind{
		NotifyEventDecisionBlocked,
		NotifyEventScheduleDeadlockSCC,
		NotifyEventBudgetAlert,
		NotifyEventShiftSummary,
	}
	for _, kind := range validKinds {
		if !IsValidNotifyEventKind(kind) {
			t.Fatalf("expected kind %q to be valid", kind)
		}
		ev := sampleNotifyEvent()
		ev.Kind = kind
		if err := ev.Validate(); err != nil {
			t.Fatalf("Validate(%q): %v", kind, err)
		}
	}
	if IsValidNotifyEventKind("custom.ping") || IsValidNotifyEventKind("") {
		t.Fatal("unknown or empty notify event kind must be rejected")
	}
}

func TestNotifyRedactionModesSummaryAndMetadataOnly(t *testing.T) {
	ev := sampleNotifyEvent()
	ev.DigestItems = []NotifyDigestItem{
		{
			Kind:       NotifyEventBudgetAlert,
			Priority:   NotifyPriorityP2,
			TaskKey:    "VRN-1201",
			DedupeKey:  "budget:VRN-1201",
			Title:      "Deferred budget notice",
			OccurredAt: ev.OccurredAt.Add(-5 * time.Minute),
		},
	}

	metaEv, err := ev.ApplyRedaction(NotifyRedactionMetadataOnly)
	if err != nil {
		t.Fatalf("ApplyRedaction(metadata_only): %v", err)
	}
	if metaEv.RedactionMode != NotifyRedactionMetadataOnly {
		t.Fatalf("RedactionMode = %q, want metadata_only", metaEv.RedactionMode)
	}
	if metaEv.Title != "" || metaEv.Summary != "" || len(metaEv.Attributes) != 0 {
		t.Fatalf("metadata_only failed to strip prose/attributes: %+v", metaEv)
	}
	if len(metaEv.DigestItems) != 1 || metaEv.DigestItems[0].Title != "" || metaEv.DigestItems[0].TaskKey != "VRN-1201" {
		t.Fatalf("metadata_only digest item mismatch: %+v", metaEv.DigestItems)
	}
	if err := metaEv.Validate(); err != nil {
		t.Fatalf("redacted metadata_only event Validate: %v", err)
	}
	// Original event must not be mutated.
	if ev.Title == "" || ev.Summary == "" || len(ev.Attributes) == 0 || ev.DigestItems[0].Title == "" {
		t.Fatal("ApplyRedaction mutated original NotifyEvent")
	}

	// Metadata-only validation rejects non-empty title, summary, attributes, or digest titles.
	badMetaCases := []struct {
		name   string
		mutate func(*NotifyEvent)
	}{
		{"title set", func(x *NotifyEvent) { x.Title = "leaked title" }},
		{"summary set", func(x *NotifyEvent) { x.Summary = "leaked summary" }},
		{"attributes set", func(x *NotifyEvent) { x.Attributes = map[string]string{"gate_name": "eval"} }},
		{"digest item title set", func(x *NotifyEvent) { x.DigestItems[0].Title = "leaked digest title" }},
	}
	for _, tc := range badMetaCases {
		cand, _ := ev.ApplyRedaction(NotifyRedactionMetadataOnly)
		tc.mutate(&cand)
		if err := cand.Validate(); !errors.Is(err, ErrInvalidNotifyEvent) {
			t.Fatalf("metadata_only %s: got %v, want ErrInvalidNotifyEvent", tc.name, err)
		}
	}

	// Summary mode requires non-empty title.
	noTitle := sampleNotifyEvent()
	noTitle.Title = "   "
	if err := noTitle.Validate(); !errors.Is(err, ErrInvalidNotifyEvent) {
		t.Fatalf("summary without title: got %v, want ErrInvalidNotifyEvent", err)
	}
	if _, err := ev.ApplyRedaction("full_raw"); !errors.Is(err, ErrInvalidNotifyEvent) {
		t.Fatalf("ApplyRedaction unknown mode: got %v, want ErrInvalidNotifyEvent", err)
	}
}

func TestNotifyADR0048NoHumanSurveillanceEnforcement(t *testing.T) {
	forbiddenKeys := []string{
		"operator_id",
		"operator",
		"operator_name",
		"operator_email",
		"reviewer_id",
		"user_id",
		"human_id",
		"actor_email",
		"median_review_sec",
		"fast_streak_max",
		"rubber_stamp_risk",
		"cooldown_recommended",
		"review_fatigue",
		"click_speed",
		"dwell_time_ms",
		"keystroke_rate",
		"mouse_activity",
		"human_velocity",
		"operator_latency_ms",
		"oversight",
		"surveillance_score",
	}

	for _, key := range forbiddenKeys {
		if !IsForbiddenSurveillanceKey(key) {
			t.Fatalf("expected IsForbiddenSurveillanceKey(%q) = true", key)
		}

		// Reject inside Attributes.
		ev := sampleNotifyEvent()
		ev.Attributes = map[string]string{key: "1"}
		if err := ev.Validate(); !errors.Is(err, ErrSurveillanceFieldForbidden) || !errors.Is(err, ErrInvalidNotifyEvent) {
			t.Fatalf("attribute %q: got %v, want ErrSurveillanceFieldForbidden", key, err)
		}

		// Reject as top-level JSON field on wire.
		raw, _ := json.Marshal(NotifySendParams{Event: sampleNotifyEvent()})
		injected := strings.Replace(string(raw), `"event":{`, `"event":{"`+key+`":"x",`, 1)
		if _, err := ParseNotifySendParams([]byte(injected)); !errors.Is(err, ErrSurveillanceFieldForbidden) {
			t.Fatalf("wire json key %q: got %v, want ErrSurveillanceFieldForbidden", key, err)
		}
	}

	// Legitimate agent/system keys must never trigger false positives.
	allowedKeys := []string{
		"eval_failures", "test_guard_findings", "spec_test_conflicts",
		"tasks_completed", "budget_pct", "scc_size", "clean_streak",
		"gate_name", "wave_id", "shift_duration_sec", "dispatch_count",
	}
	for _, key := range allowedKeys {
		if IsForbiddenSurveillanceKey(key) {
			t.Fatalf("false positive IsForbiddenSurveillanceKey(%q) = true", key)
		}
	}
}

func TestNotifyStrictJSONAndValidationBoundaries(t *testing.T) {
	params := NotifySendParams{
		Event:          sampleNotifyEvent(),
		IdempotencyKey: "idemp-1",
		Channel:        "ops-alerts",
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("Marshal NotifySendParams: %v", err)
	}
	parsed, err := ParseNotifySendParams(raw)
	if err != nil {
		t.Fatalf("ParseNotifySendParams valid: %v", err)
	}
	if parsed.Event.Kind != NotifyEventDecisionBlocked || parsed.Channel != "ops-alerts" {
		t.Fatalf("parsed params mismatch: %+v", parsed)
	}

	// Reject unknown fields (including wire "private" flag) and trailing tokens.
	withPrivate := strings.Replace(string(raw), `"channel":"ops-alerts"`, `"channel":"ops-alerts","private":true`, 1)
	if _, err := ParseNotifySendParams([]byte(withPrivate)); !errors.Is(err, ErrInvalidNotifyEvent) {
		t.Fatalf("unknown private field: got %v, want ErrInvalidNotifyEvent", err)
	}
	if _, err := ParseNotifySendParams(append(raw, []byte(" {}")...)); !errors.Is(err, ErrInvalidNotifyEvent) {
		t.Fatalf("trailing json: got %v, want ErrInvalidNotifyEvent", err)
	}

	// ParseNotifyEvent roundtrip & strictness.
	evRaw, _ := json.Marshal(sampleNotifyEvent())
	if _, err := ParseNotifyEvent(evRaw); err != nil {
		t.Fatalf("ParseNotifyEvent valid: %v", err)
	}
	if _, err := ParseNotifyEvent([]byte(`{"schema_version":"notify.v1","operator_id":"alice"}`)); !errors.Is(err, ErrSurveillanceFieldForbidden) {
		t.Fatalf("ParseNotifyEvent surveillance: got %v, want ErrSurveillanceFieldForbidden", err)
	}

	// ParseNotifySendResult strictness.
	if res, err := ParseNotifySendResult([]byte(`{"delivered":true,"message_id":"msg-1","provider":"webhook"}`)); err != nil || !res.Delivered {
		t.Fatalf("ParseNotifySendResult valid = (%+v, %v)", res, err)
	}
	if _, err := ParseNotifySendResult([]byte(`{"delivered":false,"retry_after_seconds":-5}`)); !errors.Is(err, ErrInvalidNotifyEvent) {
		t.Fatalf("negative retry_after_seconds: got %v, want ErrInvalidNotifyEvent", err)
	}
	if _, err := ParseNotifySendResult([]byte(`{"delivered":true,"message_id":"bad\nline"}`)); !errors.Is(err, ErrInvalidNotifyEvent) {
		t.Fatalf("multiline message_id: got %v, want ErrInvalidNotifyEvent", err)
	}

	badEvents := []struct {
		name   string
		mutate func(*NotifyEvent)
	}{
		{"wrong schema_version", func(x *NotifyEvent) { x.SchemaVersion = "notify.v2" }},
		{"unknown kind", func(x *NotifyEvent) { x.Kind = "unknown.kind" }},
		{"unknown priority", func(x *NotifyEvent) { x.Priority = "P9" }},
		{"unknown risk_level", func(x *NotifyEvent) { x.RiskLevel = "extreme" }},
		{"zero occurred_at", func(x *NotifyEvent) { x.OccurredAt = time.Time{} }},
		{"multiline title", func(x *NotifyEvent) { x.Title = "line1\nline2" }},
		{"oversized title", func(x *NotifyEvent) { x.Title = strings.Repeat("a", MaxNotifyTitleRunes+1) }},
		{"oversized summary", func(x *NotifyEvent) { x.Summary = strings.Repeat("b", MaxNotifySummaryRunes+1) }},
		{"nul in summary", func(x *NotifyEvent) { x.Summary = "abc\x00def" }},
		{"deep_link creds", func(x *NotifyEvent) { x.DeepLink = "https://user:pass@desk.example.internal/t" }},
		{"deep_link js scheme", func(x *NotifyEvent) { x.DeepLink = "javascript:alert(1)" }},
		{"private attr key", func(x *NotifyEvent) { x.Attributes = map[string]string{"private": "true"} }},
		{"secret attr key", func(x *NotifyEvent) { x.Attributes = map[string]string{"token": "xyz"} }},
		{"invalid attr key format", func(x *NotifyEvent) { x.Attributes = map[string]string{"Bad-Key": "1"} }},
		{"too many digest items", func(x *NotifyEvent) {
			x.DigestItems = make([]NotifyDigestItem, MaxNotifyDigestItems+1)
			for i := range x.DigestItems {
				x.DigestItems[i] = NotifyDigestItem{Kind: NotifyEventBudgetAlert, Priority: NotifyPriorityP2}
			}
		}},
	}
	for _, tc := range badEvents {
		cand := sampleNotifyEvent()
		tc.mutate(&cand)
		if err := cand.Validate(); !errors.Is(err, ErrInvalidNotifyEvent) {
			t.Fatalf("%s: got %v, want ErrInvalidNotifyEvent", tc.name, err)
		}
	}
}
