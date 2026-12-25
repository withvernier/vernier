package coordination_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/orchestration/coordination"
)

func TestEpisodeRetrospectivePersistsWithinDispatchLedger(t *testing.T) {
	sup, mq := retrospectiveTelemetryFixture(t)
	repo, base, head := retrospectiveGitFixture(t)
	d := coordination.CoordinatorDispatch{ID: 701, TaskKey: "VRN-1059", PartKey: "R2", ProfileID: "claude", WorktreePath: repo}
	profile := coordinator.RunnerProfile{Binary: "claude", Parser: coordinator.ParserClaudeJSONL}
	ad := sup.TrackDispatch(d, profile, 1567)
	ad.ConfigureEpisodeRepo(repo, base)
	feedRetrospectiveEvents(sup, ad, d.ID)

	now := time.Now()
	res := coordinator.RunResult{StartedAt: now.Add(-time.Second), EndedAt: now}
	sup.FinalizeDispatchTelemetry(ad, res, coordinator.DispatchCompleted, "")
	first := retrospectiveTelemetryRows(t, mq)
	if len(first) != 1 {
		t.Fatalf("got %d rows after finalization, want one", len(first))
	}
	// A repeated finalization still upserts the same projection after the worktree is gone.
	if err := os.Rename(repo, repo+"-moved"); err != nil {
		t.Fatal(err)
	}
	sup.FinalizeDispatchTelemetry(ad, res, coordinator.DispatchCompleted, "")
	rows := retrospectiveTelemetryRows(t, mq)
	if len(rows) != 1 || rows[0].ID != first[0].ID || !bytes.Equal(rows[0].Ledger, first[0].Ledger) {
		t.Fatalf("retry changed the persisted ledger or row identity: %+v", rows)
	}
	row := rows[0]
	if row.RunID != 1567 || row.DispatchID != d.ID || row.TaskID != d.TaskKey || row.Part != d.PartKey || row.DurationMs != 1000 || row.ActorKind != "worker" {
		t.Fatalf("unexpected telemetry anchors: %+v", row)
	}
	ledger, raw := decodeRetrospectiveLedger(t, row.Ledger)
	if ledger.SchemaVersion != coordinator.RunLedgerSchemaVersion || ledger.Coverage != coordinator.LedgerCoverageFull ||
		ledger.TestRunsFailed != 1 || ledger.TestRunsPassed != 1 || ledger.DeniedActions != 3 || ledger.DenyReasons["write_scope_denied"] != 2 {
		t.Fatalf("legacy ledger fields changed: %+v", ledger)
	}
	var projection retainedEpisodeAssertions
	if err := json.Unmarshal(raw, &projection); err != nil {
		t.Fatal(err)
	}
	if projection.SchemaVersion != 1 || projection.TraceSchemaVersion != coordinator.EpisodeSchemaVersion ||
		projection.RunID != row.RunID || projection.DispatchID != row.DispatchID || projection.BaseSHA != base || projection.HeadSHA != head || projection.Truncated {
		t.Fatalf("unexpected projection version or anchors: %+v", projection)
	}
	assertRetrospectiveSignals(t, projection)
	for _, excluded := range []string{
		"summary", "error_anchor", "tool output", "freeform-marker", "package-marker", "git restore", "src/missing.go",
		".git/metadata-marker", "/outside/path-marker", "src/external-link", "src/deleted.go",
	} {
		if bytes.Contains(raw, []byte(excluded)) {
			t.Errorf("projection contains %q: %s", excluded, raw)
		}
	}
}

func TestEpisodeRetrospectiveReadsLegacyAndPartialLedger(t *testing.T) {
	sup, mq := retrospectiveTelemetryFixture(t)
	legacy := json.RawMessage(`{"schema_version":1,"test_runs":7,"denied_actions":2,"auto_compactions":3}`)
	if _, err := mq.MetricsInsertRunTelemetry(t.Context(), metricsdb.MetricsInsertRunTelemetryParams{
		DispatchID: 41, RunnerProfile: "codex", Ledger: legacy,
	}); err != nil {
		t.Fatal(err)
	}
	d := coordination.CoordinatorDispatch{ID: 42, ProfileID: "codex"}
	ad := sup.TrackDispatch(d, coordinator.RunnerProfile{Binary: "codex", Parser: coordinator.ParserCodexJSONL}, 0)
	ad.ConfigureEpisodeRepo(t.TempDir(), strings.Repeat("a", 40))
	for i := range 200 {
		ad.EpisodeRecorder().Observe(coordinator.ParsedEvent{
			Kind: coordinator.EventToolEnd, IsError: true, Timestamp: time.Now(),
			Tool: &coordinator.ToolEvent{Denied: true, DenyCode: fmt.Sprintf("freeform-code-%d", i)},
		})
	}
	sup.FinalizeDispatchTelemetry(ad, coordinator.RunResult{}, coordinator.DispatchStopped, "")
	rows := retrospectiveTelemetryRows(t, mq)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want two", len(rows))
	}
	ledger, raw := decodeRetrospectiveLedger(t, rows[0].Ledger)
	if len(raw) != 0 || ledger.TestRuns != 7 || ledger.DeniedActions != 2 {
		t.Fatalf("legacy record is unreadable: %s", rows[0].Ledger)
	}
	ledger, raw = decodeRetrospectiveLedger(t, rows[1].Ledger)
	var projection retainedEpisodeAssertions
	if err := json.Unmarshal(raw, &projection); err != nil {
		t.Fatal(err)
	}
	if ledger.Coverage != coordinator.LedgerCoveragePartialNoReads || rows[1].TelemetryStatus != "interrupted" ||
		projection.Coverage != coordinator.LedgerCoveragePartialNoReads || !projection.Truncated || projection.RunID != 0 ||
		projection.DispatchID != d.ID || projection.BaseSHA != "" || projection.HeadSHA != "" || len(projection.TurningPoints) == 0 {
		t.Fatalf("partial record is unreadable: %s", rows[1].Ledger)
	}
	for _, point := range projection.TurningPoints {
		if point.Kind != coordinator.TPHookDeny || point.Code != "denied" {
			t.Fatalf("unknown denial code was retained: %+v", point)
		}
	}
	stats, err := mq.MetricsTelemetryByProfileWindow(t.Context(), time.Now().Add(-time.Hour))
	if err != nil || len(stats) != 1 || stats[0].TelemetryRuns != 2 || stats[0].TestRuns != 7 || stats[0].AutoCompactions != 3 {
		t.Fatalf("existing metrics reader returned %+v, %v", stats, err)
	}
}

func TestEpisodeRetrospectivePreservesBlindEditVerifiedPaths(t *testing.T) {
	sup, mq := retrospectiveTelemetryFixture(t)
	repo, base, _ := retrospectiveGitFixture(t)

	// Create an ephemeral file that exists during Observe (triggering TPBlindEdit)
	// and is removed before finalization so it cannot be verified in git trees.
	ephemeral := filepath.Join(repo, "src/ephemeral.go")
	if err := os.WriteFile(ephemeral, []byte("package ephemeral\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	d := coordination.CoordinatorDispatch{ID: 702, TaskKey: "VRN-1198", PartKey: "R5", ProfileID: "claude", WorktreePath: repo}
	ad := sup.TrackDispatch(d, coordinator.RunnerProfile{Binary: "claude", Parser: coordinator.ParserClaudeJSONL}, 2064)
	ad.ConfigureEpisodeRepo(repo, base)

	var sessionRecorded atomic.Bool
	// src/rollback.go is unchanged in git diff/HEAD vs base, and no test arcs or reverts happen,
	// so only retrospectivePathCandidates collecting TPBlindEdit paths can verify it.
	sup.HandleDispatchEvent(ad, d.ID, "", &sessionRecorded, coordinator.ParsedEvent{
		Kind: coordinator.EventToolStart,
		Tool: &coordinator.ToolEvent{CallID: "w1", Action: "write", Paths: []string{"src/rollback.go", "src/ephemeral.go"}},
	})
	if err := os.Remove(ephemeral); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	sup.FinalizeDispatchTelemetry(ad, coordinator.RunResult{StartedAt: now.Add(-time.Second), EndedAt: now}, coordinator.DispatchCompleted, "")
	rows := retrospectiveTelemetryRows(t, mq)
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	_, raw := decodeRetrospectiveLedger(t, rows[0].Ledger)
	var projection retainedEpisodeAssertions
	if err := json.Unmarshal(raw, &projection); err != nil {
		t.Fatal(err)
	}
	if len(projection.TurningPoints) != 2 {
		t.Fatalf("got %d turning points, want 2: %+v", len(projection.TurningPoints), projection.TurningPoints)
	}
	if projection.TurningPoints[0].Kind != coordinator.TPBlindEdit || !slices.Equal(projection.TurningPoints[0].Paths, []string{"src/rollback.go"}) {
		t.Errorf("tracked blind edit not preserved: %+v", projection.TurningPoints[0])
	}
	if projection.TurningPoints[1].Kind != coordinator.TPBlindEdit || len(projection.TurningPoints[1].Paths) != 0 {
		t.Errorf("unverified blind edit path was not filtered: %+v", projection.TurningPoints[1])
	}
	if bytes.Contains(raw, []byte("src/ephemeral.go")) || bytes.Contains(raw, []byte("blind edit:")) {
		t.Errorf("projection leaked unverified path or summary: %s", raw)
	}
}

type retainedEpisodeAssertions struct {
	SchemaVersion      int    `json:"schema_version"`
	TraceSchemaVersion int    `json:"trace_schema_version"`
	RunID              int64  `json:"run_id"`
	DispatchID         int64  `json:"dispatch_id"`
	BaseSHA            string `json:"base_sha"`
	HeadSHA            string `json:"head_sha"`
	Coverage           string `json:"coverage"`
	Truncated          bool   `json:"truncated"`
	TurningPoints      []struct {
		ID, Kind, Code string
		Repeat         int
		Paths          []string
		Failure        *coordinator.TestFailureDigest
	} `json:"turning_points"`
	TestArcs       []coordinator.TestFailArc   `json:"test_arcs"`
	AbandonedEdits []coordinator.AbandonedEdit `json:"abandoned_edits"`
	FinalDiffFiles []string                    `json:"final_diff_files"`
}

func assertRetrospectiveSignals(t *testing.T, p retainedEpisodeAssertions) {
	t.Helper()
	if !slices.Equal(p.FinalDiffFiles, []string{"src/changed.go", "src/new.go", "src/untracked.go"}) {
		t.Errorf("unexpected final diff paths: %v", p.FinalDiffFiles)
	}
	if len(p.TestArcs) != 1 || len(p.TurningPoints) != 7 {
		t.Fatalf("unexpected signals: %+v", p)
	}
	arc := p.TestArcs[0]
	blindChanged, fail, deny, unknown, blindRollback, revert, pass := p.TurningPoints[0], p.TurningPoints[1], p.TurningPoints[2], p.TurningPoints[3], p.TurningPoints[4], p.TurningPoints[5], p.TurningPoints[6]
	if blindChanged.Kind != coordinator.TPBlindEdit || !slices.Equal(blindChanged.Paths, []string{"src/changed.go"}) {
		t.Errorf("blind edit signal for changed file lost: %+v", blindChanged)
	}
	if blindRollback.Kind != coordinator.TPBlindEdit || !slices.Equal(blindRollback.Paths, []string{"src/rollback.go"}) {
		t.Errorf("blind edit signal for rollback file lost: %+v", blindRollback)
	}
	if fail.Kind != coordinator.TPTestFail || fail.Failure == nil || fail.Failure.FailureKind != coordinator.FailureKindAssertion ||
		fail.Failure.ExitCode == nil || *fail.Failure.ExitCode != 1 || !slices.Equal(fail.Failure.FailedTests, []string{"TestRegression"}) {
		t.Errorf("failure signal lost: %+v", fail)
	}
	if arc.Status != coordinator.ArcStatusResolved || arc.PivotKind != coordinator.PivotAbandonedBranch ||
		arc.FailTP != fail.ID || arc.PassTP != pass.ID || pass.Kind != coordinator.TPTestPass ||
		arc.Attempts != 1 || arc.DeniesInArc != 3 || !slices.Equal(arc.EditsBefore, []string{"src/changed.go"}) ||
		!slices.Equal(arc.NewReadsAfter, []string{"src/new.go"}) || !slices.Equal(arc.EditsAfter, []string{"src/rollback.go"}) {
		t.Errorf("test recovery arc lost: %+v", arc)
	}
	if deny.Kind != coordinator.TPHookDeny || deny.Code != "write_scope_denied" || deny.Repeat != 2 || unknown.Code != "denied" {
		t.Errorf("hook denial signals lost: %+v %+v", deny, unknown)
	}
	if revert.Kind != coordinator.TPExplicitRevert || !slices.Equal(revert.Paths, []string{"src/rollback.go"}) {
		t.Errorf("explicit rollback signal lost: %+v", revert)
	}
	if !slices.ContainsFunc(p.AbandonedEdits, func(e coordinator.AbandonedEdit) bool {
		return e.Kind == coordinator.AbandonedRevertedTracked && e.Path == "src/rollback.go" && e.AfterFailTP == fail.ID && e.WriteOps == 1
	}) || !slices.ContainsFunc(p.AbandonedEdits, func(e coordinator.AbandonedEdit) bool {
		return e.Kind == coordinator.AbandonedDeletedNew && e.Path == ""
	}) {
		t.Errorf("abandoned edits lost: %+v", p.AbandonedEdits)
	}
}

func retrospectiveTelemetryFixture(t *testing.T) (*coordination.DeskCoordinatorSupervisor, *metricsdb.Queries) {
	t.Helper()
	pool, _ := initTempPGPool(t, "episode-retrospective")
	app := &App{db: pool, project: "episode-retrospective"}
	if _, err := migrationsFor(app).migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return NewDeskCoordinatorSupervisor(app), metricsdb.New(pool)
}

func retrospectiveTelemetryRows(t *testing.T, mq *metricsdb.Queries) []metricsdb.MetricsListRunTelemetryWindowRow {
	t.Helper()
	rows, err := mq.MetricsListRunTelemetryWindow(t.Context(), metricsdb.MetricsListRunTelemetryWindowParams{
		Since: time.Now().Add(-time.Hour), RowLimit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func decodeRetrospectiveLedger(t *testing.T, raw json.RawMessage) (coordinator.RunLedgerSnapshot, json.RawMessage) {
	t.Helper()
	var ledger struct {
		coordinator.RunLedgerSnapshot
		Retrospective json.RawMessage `json:"episode_retrospective"`
	}
	if err := json.Unmarshal(raw, &ledger); err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if len(ledger.Retrospective) > 0 {
		if err := json.Compact(&compact, ledger.Retrospective); err != nil {
			t.Fatal(err)
		}
		if compact.Len() > coordinator.MaxEpisodeTraceBytes {
			t.Fatalf("projection exceeded byte cap: %d", compact.Len())
		}
	}
	return ledger.RunLedgerSnapshot, compact.Bytes()
}

func retrospectiveGitFixture(t *testing.T) (repo, base, head string) {
	t.Helper()
	repo = filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		return runExecGit(t, repo, append([]string{"-c", "commit.gpgSign=false"}, args...)...)
	}
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, path), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "--template=")
	write("src/changed.go", "package old\n")
	write("src/rollback.go", "package rollback\n")
	git("add", "src")
	git("commit", "-m", "base")
	base = git("rev-parse", "HEAD")
	write("src/changed.go", "package changed\n")
	write("src/new.go", "package newfile\n")
	git("add", "src")
	git("commit", "-m", "worker changes")
	head = git("rev-parse", "HEAD")
	write("src/untracked.go", "package untracked\n")
	if err := os.Symlink(t.TempDir(), filepath.Join(repo, "src/external-link")); err != nil {
		t.Fatal(err)
	}
	return repo, base, head
}

func feedRetrospectiveEvents(sup *coordination.DeskCoordinatorSupervisor, ad *coordination.ActiveDispatch, dispatchID int64) {
	var sessionRecorded atomic.Bool
	observe := func(kind coordinator.EventKind, call string, te coordinator.ToolEvent) {
		te.CallID = call
		sup.HandleDispatchEvent(ad, dispatchID, "", &sessionRecorded, coordinator.ParsedEvent{
			Kind: kind, IsError: te.FailureDigest != nil || te.Denied, Tool: &te,
			Summary: "freeform-marker", RawLine: "tool output from stream",
		})
	}
	observe(coordinator.EventToolStart, "edit", coordinator.ToolEvent{Action: "write", Paths: []string{"src/changed.go"}})
	observe(coordinator.EventToolStart, "bad-test", coordinator.ToolEvent{Action: "exec", Command: "go test ./src"})
	exit := 1
	observe(coordinator.EventToolEnd, "bad-test", coordinator.ToolEvent{FailureDigest: &coordinator.TestFailureDigest{
		FailureKind: coordinator.FailureKindAssertion, ExitCode: &exit,
		FailedTests: []string{"TestRegression", "freeform-marker with spaces"},
		Packages:    []string{"package-marker"}, ErrorAnchor: "tool output from failure",
	}})
	observe(coordinator.EventToolEnd, "denied1", coordinator.ToolEvent{Denied: true, DenyCode: "write_scope_denied"})
	observe(coordinator.EventToolEnd, "denied2", coordinator.ToolEvent{Denied: true, DenyCode: "write_scope_denied"})
	observe(coordinator.EventToolEnd, "unknown", coordinator.ToolEvent{Denied: true, DenyCode: "freeform-marker"})
	observe(coordinator.EventToolStart, "read", coordinator.ToolEvent{Action: "read", Paths: []string{
		"src/new.go", ".git/metadata-marker", "/outside/path-marker", "src/missing.go", "src/external-link",
	}})
	observe(coordinator.EventToolStart, "recover", coordinator.ToolEvent{Action: "write", Paths: []string{"src/rollback.go", "src/deleted.go"}})
	observe(coordinator.EventToolStart, "revert", coordinator.ToolEvent{Action: "exec", Command: "git restore -- src/rollback.go src/missing.go"})
	observe(coordinator.EventToolEnd, "revert", coordinator.ToolEvent{})
	observe(coordinator.EventToolStart, "ok-test", coordinator.ToolEvent{Action: "exec", Command: "go test ./src"})
	observe(coordinator.EventToolEnd, "ok-test", coordinator.ToolEvent{})
}
