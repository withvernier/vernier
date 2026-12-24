package observability_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/transaction"
)

const (
	frictionRepo    = "external-friction-fixture"
	frictionTaskID  = "11111111-1111-4111-8111-111111111111"
	frictionForeign = "22222222-2222-4222-8222-222222222222"
)

func TestImportedFrictionOptimizationPG17(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()
	var version int
	if err := pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::integer / 10000").Scan(&version); err != nil || version != 17 {
		t.Fatalf("PostgreSQL version = %d, error = %v, want PG17", version, err)
	}

	readState := func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`{"tasks":[]}`), nil
	}
	metrics := observability.Metrics{
		DB: pool, Project: frictionRepo, SkillSHA: func() string { return "fixture-skill" },
		Reports: observability.NewReports(pool, readState, observability.L4Codes{}),
	}
	if got := readFrictionOptimization(t, metrics, "6h").FrictionSummary.ExternalBySource; len(got) != 0 {
		t.Fatalf("unbound desk reported external friction: %+v", got)
	}
	for _, migration := range []string{"013_create_desk_project.sql", "014_alter_desk_project_ids.sql"} {
		desktest.MustExec(t, ctx, pool, desktest.LoadMigrationSQL(t, migration))
	}
	var projectID string
	if err := pool.QueryRow(ctx, "INSERT INTO desk_project (repo) VALUES ($1) RETURNING project_id", frictionRepo).Scan(&projectID); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	requestID := seedNativeFrictionMetrics(t, pool, now.Add(-2*time.Hour))
	before := readFrictionOptimization(t, metrics, "6h")
	if before.FrictionSummary.TotalEvents != 1 || before.FirstPassYield.DispatchesComplete != 1 ||
		len(before.RunnerEconomics) != 1 || len(before.FrictionSummary.ExternalBySource) != 0 {
		t.Fatalf("invalid mixed-window baseline: %+v", before)
	}
	a0Before := readFrictionA0Inputs(t, pool, requestID)
	q := dbgen.New(pool)
	hedwigBefore := transaction.LoadLiveHedwigSignals(ctx, q, coord.ControlLevelA0, now)

	seedImportedFrictionMetrics(t, pool, projectID, now)

	mixed := readFrictionOptimization(t, metrics, "6h")
	bySource := []observability.ExternalFrictionRow{
		{Source: "claude", Episodes: 1},
		{Source: "codex", Episodes: 2, TestFailures: 83, ExplicitReverts: 6},
	}
	if !slices.Equal(mixed.FrictionSummary.ExternalBySource, bySource) {
		t.Fatalf("6h external friction = %+v, want %+v", mixed.FrictionSummary.ExternalBySource, bySource)
	}
	mixed.FrictionSummary.ExternalBySource = before.FrictionSummary.ExternalBySource
	mixed.From, mixed.To, mixed.GeneratedAt = before.From, before.To, before.GeneratedAt
	if !reflect.DeepEqual(mixed, before) {
		t.Fatalf("native optimization metrics changed\nbefore: %+v\nafter:  %+v", before, mixed)
	}
	if a0After := readFrictionA0Inputs(t, pool, requestID); !reflect.DeepEqual(a0After, a0Before) {
		t.Fatalf("A0 inputs changed\nbefore: %+v\nafter:  %+v", a0Before, a0After)
	}
	if after := transaction.LoadLiveHedwigSignals(ctx, q, coord.ControlLevelA0, now); after != hedwigBefore {
		t.Fatalf("Hedwig signals changed from %+v to %+v", hedwigBefore, after)
	}

	hour := readFrictionOptimization(t, metrics, "1h")
	if hour.TelemetryCoverage != "no_runs" || hour.FrictionSummary.TotalEvents != 0 ||
		!slices.Equal(hour.FrictionSummary.ExternalBySource, []observability.ExternalFrictionRow{
			{Source: "codex", Episodes: 1, TestFailures: 82, ExplicitReverts: 5},
		}) {
		t.Fatalf("1h external-only report = %+v", hour)
	}
	assertExternalFrictionJSON(t, hour)

	metrics.Project = "unselected-repo"
	if got := readFrictionOptimization(t, metrics, "6h").FrictionSummary.ExternalBySource; len(got) != 0 {
		t.Fatalf("unselected repository reported external friction: %+v", got)
	}
}

func seedNativeFrictionMetrics(t *testing.T, pool *pgxpool.Pool, occurredAt time.Time) int64 {
	t.Helper()
	ctx := t.Context()
	desktest.MustExec(t, ctx, pool, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'Native fixture', 'local')`, frictionTaskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO item (task_id, repo, branch) VALUES ($1, $2, 'main')`, frictionTaskID, frictionRepo)
	desktest.MustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'sha256:plan')`, frictionTaskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1, 1, 'R1')`, frictionTaskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'Native evaluation')`, frictionTaskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)`, frictionTaskID)
	var planRequestID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref, requested_at)
		VALUES ($1, 1, 'local', 'agent', 'sha256:plan', $2) RETURNING id`, frictionTaskID, occurredAt).Scan(&planRequestID); err != nil {
		t.Fatalf("insert plan review request: %v", err)
	}
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO decision (request_id, actor_id, verdict, reason, decided_at)
		VALUES ($1, 'local', 'approve', 'native fixture', $2)`, planRequestID, occurredAt)
	var requestID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at)
		VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:fixture', $2) RETURNING id`, frictionTaskID, occurredAt).Scan(&requestID); err != nil {
		t.Fatalf("insert result review request: %v", err)
	}
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO review_scenario_evidence (request_id, position, scenario, required, status)
		VALUES ($1, 0, 'native evaluation', true, 'passed')`, requestID)
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO test_guard_outcome (task_id, plan_rev, part, request_id, code_sha, findings_digest, passed, evidence_ref, observed_at)
		VALUES ($1, 1, 'R1', $2, repeat('a', 40), repeat('b', 64), true, 'sha256:fixture', $3)`, frictionTaskID, requestID, occurredAt)
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO coordinator_dispatch (task_id, task_key, part_key, profile_id, status, created_at, started_at, ended_at)
		VALUES ($1, 'VRN-1', 'R1', 'native', 'completed', $2, $2, $2)`, frictionTaskID, occurredAt)
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO harness_event (occurred_at, project_key, kind, code, is_first_error)
		VALUES ($1, $2, 'cli_error', 'native_fixture', true)`, occurredAt, frictionRepo)
	return requestID
}

func readFrictionA0Inputs(t *testing.T, pool *pgxpool.Pool, requestID int64) coord.AutonomyGateInput {
	t.Helper()
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	sub, err := dbgen.New(tx).AutonomyGetSubmitContext(ctx, requestID)
	if err != nil {
		t.Fatal(err)
	}
	service := transaction.Services{DB: pool, Project: frictionRepo}
	input, _ := service.NewWork(ctx, tx).BuildSubmitAutonomyInput(frictionTaskID, transaction.Command{}, sub)
	if input.EvaluatorPassed == nil || !*input.EvaluatorPassed ||
		input.TreeSHAMatched == nil || !*input.TreeSHAMatched ||
		input.TestGuardPassed == nil || !*input.TestGuardPassed {
		t.Fatalf("native A0 evidence fixture failed: %+v", input)
	}
	return input
}

func seedImportedFrictionMetrics(t *testing.T, pool *pgxpool.Pool, projectID string, now time.Time) {
	t.Helper()
	ctx := t.Context()
	longTrace := coordinator.EpisodeTrace{
		Coverage: coordinator.LedgerCoverageNone, TotalSteps: 88,
		TestRuns: 83, TestRunsPassed: 1, TestRunsFailed: 82, Truncated: true,
	}
	for i := 1; i <= 80; i++ {
		longTrace.TurningPoints = append(longTrace.TurningPoints, coordinator.TurningPoint{
			ID: fmt.Sprintf("tp-%d", i), Step: i, Kind: coordinator.TPTestFail,
		})
	}
	raw, err := longTrace.MarshalCompactJSON()
	if err != nil || !strings.Contains(string(raw), `"id":"tp-80"`) {
		t.Fatalf("marshal truncated fixture: %v, %d bytes", err, len(raw))
	}

	// Seed extra private fields directly to exercise the metrics projection even
	// when a stored JSON object bypasses validation at the import endpoint.
	privateTrace := string(raw[:len(raw)-1]) + `,"session_id":"fixture-session","actor":"fixture-actor","text":"fixture-private-text"}`
	shortTrace := `{"schema_version":1,"coverage":"none","total_steps":3,"test_runs":2,"test_runs_passed":1,"test_runs_failed":1,"edits_after_last_test":0,"turning_points":[{"id":"tp-1","step":1,"kind":"test_fail"},{"id":"tp-2","step":2,"kind":"test_pass"},{"id":"tp-3","step":3,"kind":"explicit_revert"}]}`
	passTrace := `{"schema_version":1,"coverage":"none","total_steps":1,"test_runs":1,"test_runs_passed":1,"test_runs_failed":0,"edits_after_last_test":0,"turning_points":[{"id":"tp-1","step":1,"kind":"test_pass"}]}`
	q := dbgen.New(pool)
	insert := func(project, source, trace, session string, observedAt time.Time, want int64) {
		t.Helper()
		count, err := q.InsertImportedEpisode(ctx, dbgen.InsertImportedEpisodeParams{
			DeskProjectID: project, Source: source, ObservedAt: observedAt,
			CanonicalTrace: trace, SessionIDHash: fmt.Sprintf("%x", sha256.Sum256([]byte(session))),
		})
		if err != nil || count != want {
			t.Fatalf("import %s wrote %d rows, error = %v, want %d", source, count, err, want)
		}
	}
	insert(projectID, "codex", privateTrace, "fixture-session", now.Add(-15*time.Minute), 1)
	insert(projectID, "codex", privateTrace, "fixture-session", now.Add(-15*time.Minute), 0)
	insert(projectID, "codex", shortTrace, "older", now.Add(-3*time.Hour), 1)
	insert(projectID, "claude", passTrace, "success", now.Add(-2*time.Hour), 1)
	insert(frictionForeign, "codex", shortTrace, "older", now.Add(-15*time.Minute), 1)
	insert(projectID, "agy", shortTrace, "expired", now.Add(-8*time.Hour), 1)
	insert(projectID, "cursor", shortTrace, "future", now.Add(time.Hour), 1)
	desktest.MustExec(t, ctx, pool, `UPDATE coordinator_journal SET created_at = $1 WHERE kind = 'external_episode'`, now.Add(-24*time.Hour))
}

func readFrictionOptimization(t *testing.T, metrics observability.Metrics, window string) observability.OptimizationMetricsResponse {
	t.Helper()
	report, err := metrics.Optimization(t.Context(), window)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func assertExternalFrictionJSON(t *testing.T, report observability.OptimizationMetricsResponse) {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"session_id", "fixture-session", "actor", "fixture-actor", "text", "fixture-private-text", "tp-80"} {
		if strings.Contains(string(raw), fmt.Sprintf("%q", private)) {
			t.Errorf("optimization metrics exposed %q", private)
		}
	}
	var decoded struct {
		FrictionSummary struct {
			External json.RawMessage `json:"external_by_source"`
		} `json:"friction_summary"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	const want = `[{"source":"codex","episodes":1,"test_failures":82,"explicit_reverts":5}]`
	if got := string(decoded.FrictionSummary.External); got != want {
		t.Fatalf("external metrics JSON = %s, want %s", got, want)
	}
}
