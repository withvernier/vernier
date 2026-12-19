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
