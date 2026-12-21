package observability

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"vernier/internal/desk/dbgen/metricsdb"
)

func TestOTelRecordsTimelineAndAttributes(t *testing.T) {
	at := time.Date(2026, 1, 1, 15, 0, 0, 123, time.FixedZone("MSK", 3*60*60))
	spans := []metricsdb.MetricsListRunTelemetryWindowRow{
		{CreatedAt: at, Model: " gpt ", RunnerProfile: " ", Status: "FAILED", CostUsd: 0.12345671},
	}
	events := []metricsdb.HarnessEvent{
		{OccurredAt: at, Kind: "cli_retry", Meta: json.RawMessage(`{"secret":"not-for-export"}`)},
		{OccurredAt: at.Add(-time.Minute), Kind: "hook_block", RunnerProfile: "claude", ProjectKey: " test ", SkillSha: " pinned "},
	}
	got := otelRecords(spans, events, "project", "current")
	if len(got) != 3 || got[0].Name != "vernier.harness.hook_block" || got[1].Name != "gen_ai.invoke_agent" || got[2].Name != "vernier.harness.cli_retry" {
		t.Fatalf("timeline order: %+v", got)
	}
	if got[0].Status != "error" || got[0].Resource["vernier.project"] != "test" || got[0].Resource["vernier.skill.sha256"] != "pinned" || got[0].Attributes["gen_ai.provider.name"] != "anthropic" {
		t.Fatalf("event metadata: %+v", got[0])
	}
	span := got[1]
	if span.Status != "error" || span.Timestamp != "2026-01-01T12:00:00.000000123Z" || span.Attributes["gen_ai.agent.name"] != "gpt" ||
		span.Attributes["gen_ai.provider.name"] != "openai" || span.Attributes["gen_ai.usage.cost_usd"] != 0.123457 || span.Attributes["vernier.skill.sha256"] != "current" {
		t.Fatalf("span attributes: %+v", span)
	}
	raw, err := json.Marshal(got)
	if err != nil || bytes.Contains(raw, []byte("not-for-export")) {
		t.Fatalf("unexpected metadata in export or marshal failure: %v", err)
	}
}

func TestOTelSpanIncludesLedgerAndRotAttributesWithoutSecrets(t *testing.T) {
	at := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	ledger := json.RawMessage(`{
		"schema_version":1,"coverage":"full","tool_calls_total":9,"tool_errors_total":2,
		"files_read":4,"files_written":2,"write_ops":5,"blind_edits":1,"denied_actions":3,
		"test_runs":2,"test_runs_passed":1,"test_runs_failed":1,"edit_fail_loops":1,
		"edits_after_last_test":1,"max_same_file_edits":3,"auto_compactions":1,"rot_aborted":true,
		"rot":{"level":"abort","code":"denied_loop","advice":"secret-advice-must-not-export","identical_loops":4,"step_input_tokens":160000,"context_window_pct":80},
		"extra_secret":"must-not-leak"
	}`)
	spans := []metricsdb.MetricsListRunTelemetryWindowRow{
		{
			CreatedAt: at, Model: "claude-sonnet", RunnerProfile: "claude", Status: "failed",
			ActorKind: "worker", TelemetryStatus: "complete", ThinkingTokens: 420, Ledger: ledger,
		},
	}
	got := otelRecords(spans, nil, "project", "sha")
	if len(got) != 1 {
		t.Fatalf("expected 1 span, got %d", len(got))
	}
	attrs := got[0].Attributes
	checks := map[string]any{
		"gen_ai.usage.thinking_tokens":      int64(420),
		"vernier.actor.kind":                "worker",
		"vernier.telemetry.status":          "complete",
		"vernier.ledger.coverage":           "full",
		"vernier.ledger.tool_calls_total":   9,
		"vernier.ledger.blind_edits":        1,
		"vernier.ledger.denied_actions":     3,
		"vernier.ledger.test_runs":          2,
		"vernier.ledger.edit_fail_loops":    1,
		"vernier.ledger.auto_compactions":   1,
		"vernier.rot.level":                 "abort",
		"vernier.rot.code":                  "denied_loop",
		"vernier.rot.identical_loops":       4,
		"vernier.rot.step_input_tokens":     int64(160000),
		"vernier.rot.context_window_pct":    80,
		"vernier.rot.aborted":               true,
	}
	for k, want := range checks {
		if attrs[k] != want {
			t.Fatalf("attr %q = %#v, want %#v", k, attrs[k], want)
		}
	}
	raw, err := json.Marshal(got)
	if err != nil || bytes.Contains(raw, []byte("must-not-leak")) || bytes.Contains(raw, []byte("secret-advice-must-not-export")) {
		t.Fatalf("unexpected secret in OTel export: err=%v raw=%s", err, raw)
	}
}
