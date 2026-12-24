package coordination_test

import (
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/orchestration/coordination"
)

func TestDispatchTelemetryFlushSurvivesRestart(t *testing.T) {
	pool, _ := initTempPGPool(t, "telemetry-flush-restart")
	app := &App{db: pool, project: "telemetry-flush"}
	if _, err := migrationsFor(app).migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	sup := NewDeskCoordinatorSupervisor(app)
	d := coordination.CoordinatorDispatch{ID: 73, WorkRunID: 92, TaskKey: "VRN-1078", PartKey: "R1", ProfileID: "codex"}
	ad := sup.TrackDispatch(d, coordinator.RunnerProfile{
		Binary: "codex", Parser: coordinator.ParserCodexJSONL, Args: []string{"--model", "gpt-5.3-codex"},
	}, d.WorkRunID)
	t.Cleanup(func() { sup.FinalizeDispatchTelemetry(ad, coordinator.RunResult{}, coordinator.DispatchStopped, "") })
	mq := metricsdb.New(pool)

	var session atomic.Bool
	step := coordinator.ParsedEvent{Usage: &coordinator.TokenUsage{
		MessageID: "turn-1", InputTokens: 1000, CachedTokens: 500, OutputTokens: 100, ThinkingTokens: 20,
	}}
	sup.HandleDispatchEvent(ad, d.ID, "", &session, step)
	first := waitForDispatchTelemetry(t, mq, 1000)
	if first.CostUsd != 0.002363 || first.Model != "gpt-5.3-codex" || first.Status != coordinator.DispatchRunning ||
		first.TelemetryStatus != "partial" || first.RunID != d.WorkRunID || first.ThinkingTokens != 20 {
		t.Fatalf("unexpected first checkpoint: %+v", first)
	}

	sup.HandleDispatchEvent(ad, d.ID, "", &session, step)
	sup.HandleDispatchEvent(ad, d.ID, "", &session, coordinator.ParsedEvent{Usage: &coordinator.TokenUsage{
		MessageID: "turn-2", InputTokens: 1000, CachedTokens: 500, OutputTokens: 100,
	}})
	second := waitForDispatchTelemetry(t, mq, 2000)
	if second.ID != first.ID || second.CachedTokens != 1000 || second.TokensOut != 200 || second.CostUsd != 0.004725 {
		t.Fatalf("unexpected second checkpoint: %+v", second)
	}

	// A new supervisor has an empty in-memory registry, as it would after a restart.
	restarted := NewDeskCoordinatorSupervisor(app)
	restarted.RecordOrphanInterrupted(t.Context(), d, "")
	restarted.RecordOrphanInterrupted(t.Context(), d, "")
	got := waitForDispatchTelemetry(t, mq, 2000)
	if got.ID != first.ID || got.Status != coordinator.DispatchStopped || got.TelemetryStatus != "partial" ||
		got.CostUsd != second.CostUsd || got.CachedTokens != second.CachedTokens || got.Model != second.Model {
		t.Fatalf("restart lost saved telemetry: %+v", got)
	}
}

func TestDispatchTelemetryFlushYieldsToFinalUsage(t *testing.T) {
	sup, mq := retrospectiveTelemetryFixture(t)
	d := coordination.CoordinatorDispatch{ID: 83, TaskKey: "VRN-1078", PartKey: "R1", ProfileID: "claude"}
	ad := sup.TrackDispatch(d, coordinator.RunnerProfile{Binary: "claude", Parser: coordinator.ParserClaudeJSONL}, 93)
	t.Cleanup(func() { sup.FinalizeDispatchTelemetry(ad, coordinator.RunResult{}, coordinator.DispatchStopped, "") })
	var session atomic.Bool
	sup.HandleDispatchEvent(ad, d.ID, "", &session, coordinator.ParsedEvent{
		Model: "claude-sonnet-4-5",
		Usage: &coordinator.TokenUsage{InputTokens: 4000, OutputTokens: 1000, CacheCreationTokens: 100},
	})
	first := waitForDispatchTelemetry(t, mq, 4000)
	if first.CostUsd != 0.027375 || first.CacheCreationTokens != 100 {
		t.Fatalf("unexpected estimate before stop: %+v", first)
	}

	// The provider can report smaller authoritative totals than streamed steps.
	sup.HandleDispatchEvent(ad, d.ID, "", &session, coordinator.ParsedEvent{
		Usage: &coordinator.TokenUsage{InputTokens: 2000, OutputTokens: 500, CostUSD: 0.004, Cumulative: true},
	})
	sup.FinalizeDispatchTelemetry(ad, coordinator.RunResult{}, coordinator.DispatchStopped, "")
	got := waitForDispatchTelemetry(t, mq, 2000)
	if got.ID != first.ID || got.TokensOut != 500 || got.CostUsd != 0.004 ||
		got.Status != coordinator.DispatchStopped || got.TelemetryStatus != "partial" {
		t.Fatalf("final usage did not replace checkpoint: %+v", got)
	}
}

func waitForDispatchTelemetry(t *testing.T, mq *metricsdb.Queries, wantInput int64) metricsdb.MetricsListRunTelemetryWindowRow {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rows := retrospectiveTelemetryRows(t, mq)
		if len(rows) == 1 && rows[0].TokensIn == wantInput {
			return rows[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("wanted one row with %d input tokens, got %+v", wantInput, rows)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
