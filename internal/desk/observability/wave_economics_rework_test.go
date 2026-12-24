package observability

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
)

func TestWaveEconomicsRework(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	t.Run("telemetry UUID", func(t *testing.T) { testReworkTelemetryUUID(t, &suite) })
	t.Run("returned result", func(t *testing.T) { testReworkReturnedResult(t, &suite) })
	t.Run("retry lineage", func(t *testing.T) { testReworkRetryLineage(t, &suite) })
	t.Run("superseded attempt", func(t *testing.T) { testReworkSupersededAttempt(t, &suite) })
	t.Run("decision latency", func(t *testing.T) { testReworkDecisionLatency(t, &suite) })
}

func testReworkTelemetryUUID(t *testing.T, suite *desktest.Suite) {
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	// Recreate the pre-upgrade table shape and leave a legacy row for migration 056.
	if _, err := tx.Exec(ctx, `
		ALTER TABLE run_telemetry DROP COLUMN telemetry_uuid;
		DROP INDEX idx_run_telemetry_task_part_created_at;
		INSERT INTO run_telemetry (dispatch_id, run_id) VALUES (92001, 31)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, desktest.LoadMigrationSQL(t, "extra/056_wave_economics_telemetry_uuid.sql")); err != nil {
		t.Fatal(err)
	}
	var uuid string
	if err := tx.QueryRow(ctx, `SELECT telemetry_uuid::text FROM run_telemetry WHERE dispatch_id = 92001`).Scan(&uuid); err != nil {
		t.Fatal(err)
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO run_telemetry (dispatch_id, run_id, telemetry_uuid) VALUES (92002, 31, $1)
		ON CONFLICT (telemetry_uuid) DO NOTHING`, uuid)
	if err != nil || tag.RowsAffected() != 0 {
		t.Fatalf("replayed telemetry inserted %d rows: %v", tag.RowsAffected(), err)
	}
	var retried, checkpoint string
	if err := tx.QueryRow(ctx, `
		INSERT INTO run_telemetry (dispatch_id, run_id) VALUES (92002, 32)
		RETURNING telemetry_uuid::text`).Scan(&retried); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO run_telemetry (dispatch_id, run_id, duration_ms) VALUES (92001, 31, 2500)
		ON CONFLICT (dispatch_id) WHERE dispatch_id > 0 DO UPDATE SET duration_ms = EXCLUDED.duration_ms
		RETURNING telemetry_uuid::text`).Scan(&checkpoint); err != nil {
		t.Fatal(err)
	}
	if retried == uuid || checkpoint != uuid {
		t.Fatalf("legacy=%s retry=%s checkpoint=%s", uuid, retried, checkpoint)
	}
}

func testReworkReturnedResult(t *testing.T, suite *desktest.Suite) {
	pool, first := seedReworkProject(t, suite)
	seedReworkDecision(t, pool, first, "return", 15)
	second := seedReworkRequest(t, pool, "sha256:rework", 30)
	seedReworkDecision(t, pool, second, "approve", 35)
	ctx := t.Context()
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, started_at, ended_at, outcome, request_id)
		VALUES
			($1, 1, 'R1', 'root-a', 'branch-a', 'base', $2, $3, 'submitted', $4),
			($1, 1, 'R1', 'root-b', 'branch-b', 'base', $5, $6, 'stopped', NULL),
			($1, 1, 'R1', 'root-c', 'branch-c', 'base', $7, $8, 'submitted', $9)`,
		waveTestTask, waveSecond(0), waveSecond(10), first, waveSecond(11), waveSecond(14),
		waveSecond(20), waveSecond(30), second)
	// Supplementary snapshots without dispatch IDs must not multiply work-run time.
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO run_telemetry (run_id, task_id, part, duration_ms, created_at)
		SELECT w.id, w.task_id::text, w.part, 99999, $2
		FROM work_run w CROSS JOIN generate_series(1, 2)
		WHERE w.request_id = $1`, second, waveSecond(25))

	report := readReworkReport(t, pool, waveTestRepo, 0, 40)
	requireWaveNumber(t, "corrective agent-seconds", report.ReworkTime, 10)
	requireWaveNumber(t, "resolved artifact gate-seconds", report.DecisionLatency, 10)
	if report.ReworkCoverage != (WaveTimingCoverage{State: "complete", Measured: 1}) ||
		report.GateCoverage != (WaveTimingCoverage{State: "complete", Measured: 2}) {
		t.Fatalf("unexpected coverage: %+v", report)
	}
	report = readReworkReport(t, pool, waveTestRepo, 23, 27)
	requireWaveNumber(t, "clipped rework interval", report.ReworkTime, 4)
	if report.DecisionLatency != nil || report.GateCoverage.State != "no_data" {
		t.Fatalf("gate cohort should be empty: %+v", report)
	}
	report = readReworkReport(t, pool, "another-project", 0, 40)
	if report.ReworkTime != nil || report.DecisionLatency != nil ||
		report.ReworkCoverage.State != "no_data" || report.GateCoverage.State != "no_data" {
		t.Fatalf("another project should be empty: %+v", report)
	}
}

func testReworkRetryLineage(t *testing.T, suite *desktest.Suite) {
	pool, _ := seedReworkProject(t, suite)
	ctx := t.Context()
	var runID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, started_at, ended_at, outcome)
		VALUES ($1, 1, 'R1', 'root', 'branch', 'base', $2, $3, 'stopped') RETURNING id`,
		waveTestTask, waveSecond(1), waveSecond(9)).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	first := seedReworkDispatch(t, pool, "", "stopped", 42, 0, 10)
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO run_telemetry (dispatch_id, run_id, created_at) VALUES ($1, $2, $3)`, first, runID, waveSecond(9))
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO run_check_outcome (run_id, task_id, plan_rev, part, check_key, code_sha, tree_sha, passed, evidence_ref, observed_at)
		VALUES ($1, $2, 1, 'R1', 'test', repeat('a', 40), repeat('b', 40), false, 'evidence', $3)`,
		runID, waveTestTask, waveSecond(8))
	seedReworkDispatch(t, pool, "retry", "completed", 42, 12, 20)
	seedReworkDispatch(t, pool, "", "failed", 42, 21, 22)
	seedReworkDispatch(t, pool, "retry", "completed", 42, 23, 28)
	crashed := seedReworkDispatch(t, pool, "", "stopped", 43, 29, 30)
	resumed := seedReworkDispatch(t, pool, "auto_resume", "completed", 44, 31, 33)
	desktest.MustExec(t, ctx, pool, `UPDATE coordinator_dispatch SET resumed_by_dispatch_id = $1 WHERE id = $2`, resumed, crashed)
	seedReworkDispatch(t, pool, "retry", "completed", 99, 34, 36)

	report := readReworkReport(t, pool, waveTestRepo, 0, 20)
	requireWaveNumber(t, "artifact-bound check failure", report.ReworkTime, 8)
	if report.ReworkCoverage != (WaveTimingCoverage{State: "complete", Measured: 1}) {
		t.Fatalf("retry should have one predecessor as of cutoff: %+v", report)
	}
	report = readReworkReport(t, pool, waveTestRepo, 0, 40)
	requireWaveNumber(t, "only attributed rework", report.ReworkTime, 8)
	if report.ReworkCoverage != (WaveTimingCoverage{State: "partial", Measured: 1, Unknown: 2}) {
		t.Fatalf("ambiguous and unlinked retries should be unknown: %+v", report)
	}
}

func testReworkSupersededAttempt(t *testing.T, suite *desktest.Suite) {
	pool, _ := seedReworkProject(t, suite)
	first := seedReworkDispatch(t, pool, "", "stopped", 42, 0, 10)
	replacement := seedReworkDispatch(t, pool, "auto_resume", "running", 43, 12, 17)
	ctx := t.Context()
	desktest.MustExec(t, ctx, pool, `
		WITH old AS (
			INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, started_at, ended_at, outcome)
			VALUES ($1, 1, 'R1', 'root', 'branch', 'base', $2, $3, 'superseded') RETURNING id
		)
		UPDATE coordinator_dispatch SET work_run_id = old.id, resumed_by_dispatch_id = $4
		FROM old WHERE coordinator_dispatch.id = $5`, waveTestTask, waveSecond(1), waveSecond(9), replacement, first)
	desktest.MustExec(t, ctx, pool, `UPDATE coordinator_dispatch SET ended_at = NULL WHERE id = $1`, replacement)

	report := readReworkReport(t, pool, waveTestRepo, 0, 20)
	if report.ReworkTime != nil || report.ReworkCoverage != (WaveTimingCoverage{State: "partial", Unresolved: 1}) {
		t.Fatalf("unfinished corrective interval should be unresolved: %+v", report)
	}
	desktest.MustExec(t, ctx, pool, `
		UPDATE coordinator_dispatch SET status = 'completed', ended_at = $2 WHERE id = $1`, replacement, waveSecond(17))
	report = readReworkReport(t, pool, waveTestRepo, 0, 20)
	requireWaveNumber(t, "replacement of superseded run", report.ReworkTime, 5)
	if report.ReworkCoverage != (WaveTimingCoverage{State: "complete", Measured: 1}) {
		t.Fatalf("supersession should have one corrective interval: %+v", report)
	}
}

func testReworkDecisionLatency(t *testing.T, suite *desktest.Suite) {
	for _, tt := range []struct {
		name                string
		decided, closed     int
		want                *float64
		measured, open, bad int
		replace             bool
	}{
		{name: "open", open: 1},
		{name: "future decision", decided: 40, open: 1},
		{name: "decided", decided: 18, want: waveReworkSeconds(8), measured: 1},
		{name: "closed", closed: 16, want: waveReworkSeconds(6), measured: 1},
		{name: "closure bounds later decision", decided: 18, closed: 16, want: waveReworkSeconds(6), measured: 1},
		{name: "decision before closure", decided: 18, closed: 19, want: waveReworkSeconds(8), measured: 1},
		{name: "invalid ordering", decided: 8, bad: 1},
		{name: "superseded", replace: true, bad: 1, open: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, request := seedReworkProject(t, suite)
			if tt.decided != 0 {
				seedReworkDecision(t, pool, request, "approve", tt.decided)
			}
			if tt.closed != 0 {
				desktest.MustExec(t, t.Context(), pool, `
					UPDATE task SET closed_status = 'cancelled', closed_at = $2 WHERE id = $1`, waveTestTask, waveSecond(tt.closed))
			}
			if tt.replace {
				seedReworkRequest(t, pool, "sha256:replacement", 16)
			}
			report := readReworkReport(t, pool, waveTestRepo, 0, 20)
			if !reflect.DeepEqual(report.DecisionLatency, tt.want) ||
				report.GateCoverage.Measured != tt.measured || report.GateCoverage.Unresolved != tt.open ||
				report.GateCoverage.Unknown != tt.bad || (report.GateCoverage.State == "complete") != (tt.measured > 0) {
				t.Fatalf("unexpected latency or coverage: %+v", report)
			}
			requirePrivateReworkReport(t, report)
		})
	}
}

func waveReworkSeconds(seconds float64) *float64 { return &seconds }

func requirePrivateReworkReport(t *testing.T, report WaveEconomicsReworkReport) {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	allowed := []string{"project", "cutoff", "decision_latency", "rework_time", "rework_coverage", "decision_latency_coverage"}
	if len(fields) != len(allowed) {
		t.Fatalf("unexpected public fields: %s", raw)
	}
	for _, key := range allowed {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing public field %q", key)
		}
	}
	for _, forbidden := range []string{"human", "operator", "actor", "reviewer", "requested_by", "holder", "telemetry_uuid", "task_id", "request_id", "artifact_ref", "private-", waveTestTask} {
		if strings.Contains(string(raw), forbidden) {
			t.Errorf("private value or dimension %q in %s", forbidden, raw)
		}
	}
}

func seedReworkProject(t *testing.T, suite *desktest.Suite) (*pgxpool.Pool, int64) {
	t.Helper()
	_, pool := suite.Database(t, desktest.Project)
	id := seedWaveReview(t, pool)
	desktest.MustExec(t, t.Context(), pool, `INSERT INTO item (task_id, repo) VALUES ($1, $2)`, waveTestTask, waveTestRepo)
	return pool, id
}

func seedReworkDecision(t *testing.T, pool *pgxpool.Pool, request int64, verdict string, seconds int) {
	t.Helper()
	desktest.MustExec(t, t.Context(), pool, `
		INSERT INTO decision (request_id, actor_id, verdict, decided_at)
		SELECT id, reviewer, $2, $3 FROM review_request WHERE id = $1`, request, verdict, waveSecond(seconds))
}

func seedReworkRequest(t *testing.T, pool *pgxpool.Pool, artifact string, seconds int) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at)
		VALUES ($1, 1, 'R1', 'private-reviewer', 'private-submitter', $2, $3) RETURNING id`,
		waveTestTask, artifact, waveSecond(seconds)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func seedReworkDispatch(t *testing.T, pool *pgxpool.Pool, trigger, status string, rev int64, start, end int) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO coordinator_dispatch (task_id, task_key, part_key, repo, trigger_event, status, trigger_rev, created_at, started_at, ended_at)
		VALUES ($1, 'VRN-wave', 'R1', $2, $3, $4, $5, $6, $6, $7) RETURNING id`,
		waveTestTask, waveTestRepo, trigger, status, rev, waveSecond(start), waveSecond(end)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func readReworkReport(t *testing.T, pool *pgxpool.Pool, project string, since, cutoff int) WaveEconomicsReworkReport {
	t.Helper()
	report, err := (Reports{db: pool}).WaveEconomicsRework(t.Context(), project, waveSecond(since), waveSecond(cutoff))
	if err != nil {
		t.Fatal(err)
	}
	return report
}
