package coordination

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/coordinator"
)

func TestWorkerLedgerCountsCompletedTurnsAcrossCompaction(t *testing.T) {
	sup := &DeskCoordinatorSupervisor{}
	profile := coordinator.RunnerProfile{Parser: coordinator.ParserCodexJSONL}
	d := CoordinatorDispatch{ID: 1, ProfileID: "codex"}
	ad := sup.TrackDispatch(d, profile, 1)
	var recorded atomic.Bool
	observeSegment := func(lines ...string) {
		t.Helper()
		if err := coordinator.ScanStream(strings.NewReader(strings.Join(lines, "\n")), coordinator.StreamStdout,
			coordinator.NewLineParser(profile.Parser), 0, func(ev coordinator.ParsedEvent) {
				sup.HandleDispatchEvent(ad, d.ID, ev.SessionID, &recorded, ev)
			}); err != nil {
			t.Fatal(err)
		}
	}

	observeSegment(
		`{"type":"thread.started","thread_id":"before"}`,
		`{"type":"turn.started"}`,
		`{"type":"item.completed","item":{"id":"test","type":"command_execution","command":"go test ./...","exit_code":0}}`,
		`{"type":"turn.completed","turn_id":"1"}`,
		`{"type":"thread.completed","num_turns":30}`,
	)
	ad.telemetry.recordCompactedSnapshot(ad.ledger.Snapshot())
	ad.ledger = sup.newDispatchLedger(profile, d.ProfileID, "")
	observeSegment(
		`{"type":"turn.completed","turn_id":"1"}`,
		`{"type":"thread.started","thread_id":"after"}`,
		`{"type":"turn.started"}`,
		`{"type":"turn.completed"}`,
		`{"type":"turn.completed"}`,
		`{"type":"session.completed","num_turns":30}`,
	)
	sup.FinalizeDispatchTelemetry(ad, coordinator.RunResult{}, coordinator.DispatchCompleted, "")
	snap := mergeRunLedgerSnapshots(ad.telemetry.snapshotPriorLedgers(), ad.ledger.Snapshot())
	raw := ad.marshalWorkerRunLedgerJSON(snap, int(ad.telemetry.autoCompactions.Load()), false, ad.telemetry.turns.Snapshot())
	// Match the key read by the runner history query.
	var counters map[string]json.RawMessage
	if err := json.Unmarshal(raw, &counters); err != nil || string(counters["recorded_turns"]) != "2" {
		t.Fatalf("expected recorded_turns = 2, got %s, err=%v", counters["recorded_turns"], err)
	}
	if len(counters[episodeRetrospectiveKey]) == 0 {
		t.Fatal("expected the existing episode retrospective alongside calibration evidence")
	}
	got := decodeWorkerLedger(t, raw)
	if got.RecordedTurns == nil || *got.RecordedTurns != 2 || got.AutoCompactions != 1 {
		t.Fatalf("expected two completed turns and one compaction, got %+v", got)
	}
	if got.Episode == nil || got.Episode.Coverage != coordinator.LedgerCoveragePartialNoReads ||
		got.Episode.TestRunsPassed == nil || *got.Episode.TestRunsPassed != 1 ||
		got.Episode.TestRunsFailed == nil || *got.Episode.TestRunsFailed != 0 ||
		got.Episode.BlindEditFiles != nil {
		t.Fatalf("unexpected episode evidence: %+v", got.Episode)
	}
}

func TestWorkerLedgerPreservesCoverageAndZeroes(t *testing.T) {
	for _, tc := range []struct {
		coverage  string
		truncated bool
	}{
		{coverage: coordinator.LedgerCoverageNone},
		{coverage: coordinator.LedgerCoveragePartialNoReads},
		{coverage: coordinator.LedgerCoverageFull},
		{coverage: coordinator.LedgerCoverageFull, truncated: true},
	} {
		t.Run(fmt.Sprintf("%s/truncated=%t", tc.coverage, tc.truncated), func(t *testing.T) {
			zero := 0
			trace := coordinator.EpisodeTrace{
				SchemaVersion: coordinator.EpisodeSchemaVersion,
				Coverage:      tc.coverage,
				Truncated:     tc.truncated,
			}
			ledger := runLedgerPayload{
				RunLedgerSnapshot: coordinator.RunLedgerSnapshot{Coverage: tc.coverage},
				RecordedTurns:     &zero,
				Episode:           episodeIndicators(trace),
			}
			got := decodeWorkerLedger(t, ledger.marshalJSON())
			if got.RecordedTurns == nil || *got.RecordedTurns != 0 || got.Coverage != tc.coverage ||
				got.Episode == nil || got.Episode.Coverage != tc.coverage || got.Episode.Truncated != tc.truncated {
				t.Fatalf("lost zero or coverage: %+v, episode %+v", got, got.Episode)
			}
			hasToolCoverage := tc.coverage != coordinator.LedgerCoverageNone
			hasCompleteLists := hasToolCoverage && !tc.truncated
			for _, metric := range []struct {
				name  string
				value *int
				known bool
			}{
				{"total_steps", got.Episode.TotalSteps, hasToolCoverage},
				{"test_runs", got.Episode.TestRuns, hasToolCoverage},
				{"turning_points", got.Episode.TurningPoints, hasCompleteLists},
				{"abandoned_edits", got.Episode.AbandonedEdits, hasCompleteLists},
				{"blind_edit_files", got.Episode.BlindEditFiles, hasCompleteLists && tc.coverage == coordinator.LedgerCoverageFull},
			} {
				if (metric.value != nil) != metric.known || (metric.known && *metric.value != 0) {
					t.Errorf("%s: expected known zero = %t, got %v", metric.name, metric.known, metric.value)
				}
			}
		})
	}
}

func TestWorkerLedgerBoundedAndCompatible(t *testing.T) {
	const legacy = `{"schema_version":1,"coverage":"partial_no_reads","tool_calls_total":2,"blind_edits":null,"rot":{"level":"warn"},"auto_compactions":1}`
	old := decodeWorkerLedger(t, []byte(legacy))
	if old.ToolCallsTotal != 2 || old.AutoCompactions != 1 || old.Episode != nil || old.RecordedTurns != nil || old.BlindEdits != nil {
		t.Fatalf("legacy ledger decoded as %+v", old)
	}
	reasons := make(map[string]int)
	for i := range 12 {
		reasons[fmt.Sprintf("deny-%d-%s", i, strings.Repeat("x", 1600))] = i
	}
	turns := 3
	raw := (runLedgerPayload{
		RunLedgerSnapshot: coordinator.RunLedgerSnapshot{
			Coverage: coordinator.LedgerCoverageFull, ToolCallsTotal: 7, DenyReasons: reasons,
			Rot: coordinator.RotState{Level: coordinator.RotLevelAbort, Advice: strings.Repeat("x", 5000)},
		},
		AutoCompactions: 1, RotAborted: true, RecordedTurns: &turns,
		Episode: episodeIndicators(coordinator.EpisodeTrace{
			SchemaVersion: coordinator.EpisodeSchemaVersion, Coverage: coordinator.LedgerCoverageFull,
			TotalSteps: 7, TestRuns: 2,
			TurningPoints:  []coordinator.TurningPoint{{Paths: []string{"private/path"}, Summary: "private summary"}},
			TestArcs:       []coordinator.TestFailArc{{PivotKind: coordinator.PivotFocusShift}},
			AbandonedEdits: []coordinator.AbandonedEdit{{Path: "private/path"}},
		}),
	}).marshalJSON()
	if len(raw) > coordinator.MaxRunLedgerBytes || strings.Contains(string(raw), "private") {
		t.Fatalf("ledger size or content is invalid (%d bytes)", len(raw))
	}
	current := decodeWorkerLedger(t, raw)
	if current.RecordedTurns == nil || *current.RecordedTurns != 3 || current.Episode == nil ||
		current.Episode.TotalSteps == nil || *current.Episode.TotalSteps != 7 ||
		current.Episode.FocusShifts == nil || *current.Episode.FocusShifts != 1 {
		t.Fatalf("compaction lost calibration evidence: %+v, episode %+v", current, current.Episode)
	}
	var oldReader coordinator.RunLedgerSnapshot
	if err := json.Unmarshal(raw, &oldReader); err != nil || oldReader.ToolCallsTotal != 7 ||
		oldReader.Coverage != coordinator.LedgerCoverageFull || oldReader.Rot.Level != coordinator.RotLevelAbort ||
		current.AutoCompactions != 1 || current.RotAborts != 1 {
		t.Fatalf("compaction lost legacy fields: %+v, err=%v", oldReader, err)
	}
}

func decodeWorkerLedger(t *testing.T, raw []byte) runLedgerPayload {
	t.Helper()
	var got runLedgerPayload
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode worker ledger: %v", err)
	}
	return got
}
