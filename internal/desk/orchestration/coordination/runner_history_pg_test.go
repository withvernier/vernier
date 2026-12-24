package coordination_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/observability"
)

const (
	runnerHistoryTask      = "15070000-0000-4000-8000-000000000001"
	runnerHistoryOtherTask = "15070000-0000-4000-8000-000000000002"
	runnerHistoryProject   = "runner-history"
)

func TestPG17RunnerHistoryAttributesFirstDecidedRequest(t *testing.T) {
	pool, now := runnerHistoryPG(t)
	seedRunnerHistoryPlan(t, pool, runnerHistoryTask, runnerHistoryProject)
	// This request was superseded before anyone decided it.
	seedRunnerHistoryRequest(t, pool, runnerHistoryTask, "R1", "", time.Time{})
	returnedRequest := seedRunnerHistoryRequest(t, pool, runnerHistoryTask, "R1", "return", now.Add(-time.Hour))
	approvedRequest := seedRunnerHistoryRequest(t, pool, runnerHistoryTask, "R1", "approve", now.Add(-time.Minute))
	mustExec(t, t.Context(), pool, `
		INSERT INTO desk_result_risk (request_id, profile) VALUES
			($1, '{"source":"measured","changed_lines":70,"file_count":1000}'),
			($2, '{"source":"measured","changed_lines":0,"file_count":1000}')
	`, returnedRequest, approvedRequest)
	returnedRun := seedRunnerHistoryRun(t, pool, runnerHistoryTask, "R1", returnedRequest, false)
	approvedRun := seedRunnerHistoryRun(t, pool, runnerHistoryTask, "R1", approvedRequest, false)
	returnedDispatch := seedRunnerHistoryDispatch(t, pool, runnerHistoryTask, "R1", runnerHistoryProject, returnedRun, "plan_approved")
	approvedDispatch := seedRunnerHistoryDispatch(t, pool, runnerHistoryTask, "R1", runnerHistoryProject, approvedRun, "retry")
	seedRunnerHistoryTelemetry(t, pool, returnedRun, returnedDispatch, now.Add(-2*time.Hour),
		"worker", "codex", "skill-before", 800, `{"recorded_turns":3,"tool_calls_total":9,"tool_errors_total":2,"edit_fail_loops":1}`)
	seedRunnerHistoryTelemetry(t, pool, approvedRun, approvedDispatch, now.Add(-30*time.Minute),
		"worker", "claude", "skill-after", 550, `{"recorded_turns":0,"edit_fail_loops":0}`)

	query := metricsdb.MetricsRunnerHistoryParams{
		Project: runnerHistoryProject, Since: now.Add(-4 * time.Hour), AsOf: now, RowLimit: 10,
	}
	rows, err := metricsdb.New(pool).MetricsRunnerHistory(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].WorkRunID != approvedRun || rows[0].Verdict != "approve" ||
		rows[0].FirstDecided || rows[1].WorkRunID != returnedRun || rows[1].Verdict != "return" || !rows[1].FirstDecided {
		t.Fatalf("unexpected run and verdict links: %+v", rows)
	}

	reports := observability.NewReports(pool, nil, observability.L4Codes{})
	history, err := reports.RunnerHistory(t.Context(), query.Project, query.Since, query.AsOf, 10)
	if err != nil {
		t.Fatal(err)
	}
	approved, returned := history[0], history[1]
	if approved.FirstDecision != nil || approved.RunnerProfile != "claude" || approved.SkillSHA != "skill-after" ||
		approved.Workload.DiffSize != coord.ReliabilityDiffSmall || approved.RecordedTurns == nil || *approved.RecordedTurns != 0 ||
		approved.Retry == nil || !*approved.Retry || approved.Loop == nil || *approved.Loop {
		t.Fatalf("unexpected approval observation: %+v", approved)
	}
	wantWorkload := coord.ClassifyReliabilityWorkload([]string{"internal/desk/work.go"}, "[fix] worker history", new(70))
	if returned.FirstDecision == nil || returned.FirstDecision.Approved || !returned.FirstDecision.At.Equal(now.Add(-time.Hour)) ||
		returned.RunnerProfile != "codex" || returned.SkillSHA != "skill-before" || returned.Workload != wantWorkload ||
		returned.Tools == nil || *returned.Tools != (coord.ReliabilityTools{Calls: 9, Errors: 2}) ||
		returned.Loop == nil || !*returned.Loop || returned.WallTimeMS == nil || *returned.WallTimeMS != 800 {
		t.Fatalf("unexpected return observation: %+v", returned)
	}
	for _, cohort := range coord.AggregateHedwigReliability(now, history) {
		yield := cohort.FirstPassYield
		if cohort.RunnerProfile == "codex" && (yield.Denominator != 1 || yield.Value != 0) ||
			cohort.RunnerProfile == "claude" && yield.Denominator != 0 {
			t.Fatalf("unexpected first-pass yield: %+v", cohort)
		}
	}
	history, err = reports.RunnerHistory(t.Context(), query.Project, now.Add(-45*time.Minute), now, 1)
	if err != nil || len(history) != 1 || history[0].RunnerProfile != "claude" || history[0].FirstDecision != nil {
		t.Fatalf("narrow window promoted a later decision: %+v, %v", history, err)
	}
	history, err = reports.RunnerHistory(t.Context(), query.Project, query.Since, now.Add(-90*time.Minute), 10)
	if err != nil || len(history) != 1 || history[0].RunnerProfile != "codex" || history[0].FirstDecision != nil {
		t.Fatalf("read a future decision or observation: %+v, %v", history, err)
	}
}

func TestPG17RunnerHistoryScopesAndPreservesUnknowns(t *testing.T) {
	pool, now := runnerHistoryPG(t)
	seedRunnerHistoryPlan(t, pool, runnerHistoryTask, runnerHistoryProject)
	seedRunnerHistoryPlan(t, pool, runnerHistoryOtherTask, "another-project")
	pending := seedRunnerHistoryRequest(t, pool, runnerHistoryTask, "R1", "", time.Time{})
	mustExec(t, t.Context(), pool, `INSERT INTO desk_result_risk (request_id, profile)
		VALUES ($1, '{"source":"unknown","changed_lines":42}')`, pending)
	run := seedRunnerHistoryRun(t, pool, runnerHistoryTask, "R1", pending, false)
	dispatch := seedRunnerHistoryDispatch(t, pool, runnerHistoryTask, "R1", runnerHistoryProject, run, "")
	tainted := seedRunnerHistoryRun(t, pool, runnerHistoryTask, "R2", 0, true)
	taintedDispatch := seedRunnerHistoryDispatch(t, pool, runnerHistoryTask, "R2", runnerHistoryProject, tainted, "")
	other := seedRunnerHistoryRun(t, pool, runnerHistoryOtherTask, "R1", 0, false)
	otherDispatch := seedRunnerHistoryDispatch(t, pool, runnerHistoryOtherTask, "R1", "another-project", other, "")
	unlaunched := seedRunnerHistoryDispatch(t, pool, runnerHistoryTask, "R1", runnerHistoryProject, 0, "plan_approved")
	match := func(run, dispatch int64, offset int, actor, profile, ledger string) {
		t.Helper()
		seedRunnerHistoryTelemetry(t, pool, run, dispatch, now.Add(-time.Duration(offset)*time.Minute), actor, profile, "", 0, ledger)
	}
	match(run, 0, 10, "worker", "obsolete", "{}")
	match(0, dispatch, 9, "worker", "selected", `{"recorded_turns":"invalid","tool_calls_total":5}`)
	match(0, unlaunched, 8, "worker", "prelaunch", "{}")
	match(0, taintedDispatch, 7, "worker", "tainted", "{}")
	match(other, otherDispatch, 6, "worker", "other-project", "{}")
	match(run, 0, 5, "intake", "intake", "{}")
	match(run, 0, 4, "chief", "chief", "{}")
	match(run, 0, 3, "manual", "manual", "{}")
	match(other, 0, 2, "worker", "other-without-dispatch", "{}")
	match(0, 0, 1, "worker", "no-project-link", "{}")
	match(run, 0, 0, "worker", "", `{"coverage":"none","edit_fail_loops":0,"tool_calls_total":0,"tool_errors_total":0}`)

	reports := observability.NewReports(pool, nil, observability.L4Codes{})
	history, err := reports.RunnerHistory(t.Context(), runnerHistoryProject, now.Add(-time.Hour), now, 2)
	if err != nil || len(history) != 2 {
		t.Fatalf("expected exactly two observations after filtering and deduplication: %+v, %v", history, err)
	}
	if history[0].ID != fmt.Sprintf("work-run:%d", run) || history[0].RunnerProfile != "" ||
		history[1].RunnerProfile != "prelaunch" || history[0].Retry != nil {
		t.Fatalf("wrong rows selected or missing dispatch treated as a retry signal: %+v", history)
	}
	for _, row := range history {
		if row.FirstDecision != nil || row.SkillSHA != "" || row.Workload.DiffSize != coord.ReliabilityUnknown ||
			row.RecordedTurns != nil || row.Loop != nil || row.Tools != nil || row.WallTimeMS != nil {
			t.Fatalf("missing evidence became a measurement: %+v", row)
		}
	}
	history, err = reports.RunnerHistory(t.Context(), runnerHistoryProject, now.Add(-time.Hour), now.Add(-time.Minute), 10)
	if err != nil || len(history) != 2 || history[1].RunnerProfile != "selected" ||
		history[1].ID != fmt.Sprintf("work-run:%d", run) || history[1].RecordedTurns != nil || history[1].Tools != nil {
		t.Fatalf("exact dispatch-to-run link or partial counters mishandled: %+v, %v", history, err)
	}
}

func runnerHistoryPG(t *testing.T) (*pgxpool.Pool, time.Time) {
	t.Helper()
	pool, _ := initTempPGPool(t, "runner-history-")
	if _, err := migrationsFor(&App{db: pool}).migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := pool.QueryRow(t.Context(), `SELECT current_setting('server_version_num')::integer`).Scan(&version); err != nil || version/10000 != 17 {
		t.Fatalf("expected PostgreSQL 17, got %d: %v", version, err)
	}
	return pool, time.Now().UTC().Truncate(time.Second)
}

func seedRunnerHistoryPlan(t *testing.T, pool *pgxpool.Pool, task, project string) {
	t.Helper()
	ctx := t.Context()
	mustExec(t, ctx, pool, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', '[fix] worker history', 'tester')`, task)
	mustExec(t, ctx, pool, `INSERT INTO item (task_id, repo, branch) VALUES ($1, $2, 'main')`, task, project)
	mustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'plan')`, task)
	mustExec(t, ctx, pool, `INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1, 1, 'R1'), ($1, 1, 'R2')`, task)
	mustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'C1', 1, 'history')`, task)
	mustExec(t, ctx, pool, `INSERT INTO part_criterion (task_id, plan_rev, part, code, revision)
		VALUES ($1, 1, 'R1', 'C1', 1), ($1, 1, 'R2', 'C1', 1)`, task)
	request := seedRunnerHistoryRequest(t, pool, task, "", "approve", time.Now())
	mustExec(t, ctx, pool, `INSERT INTO submission (request_id, body)
		VALUES ($1, '[{"Paths":["internal/desk/work.go"]},{"Paths":["web/main.ts"]}]')`, request)
}

func seedRunnerHistoryRequest(t *testing.T, pool *pgxpool.Pool, task, part, verdict string, at time.Time) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, NULLIF($2, ''), 'reviewer', 'worker', 'plan') RETURNING id
	`, task, part).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if verdict != "" {
		mustExec(t, t.Context(), pool, `INSERT INTO decision (request_id, actor_id, verdict, decided_at)
			VALUES ($1, 'reviewer', $2, $3)`, id, verdict, at)
	}
	return id
}

func seedRunnerHistoryRun(t *testing.T, pool *pgxpool.Pool, task, part string, request int64, tainted bool) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, ended_at, outcome, request_id, tainted)
		VALUES ($1, 1, $2, '/worktree', 'work', 'base', now(),
			CASE WHEN $3::bigint = 0 THEN 'stopped' ELSE 'submitted' END, NULLIF($3, 0), $4)
		RETURNING id
	`, task, part, request, tainted).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func seedRunnerHistoryDispatch(t *testing.T, pool *pgxpool.Pool, task, part, project string, run int64, trigger string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO coordinator_dispatch (task_id, task_key, part_key, repo, profile_id, skill_sha, status, work_run_id, trigger_event)
		VALUES ($1, 'VRN-1057', $2, $3, 'configured-profile', 'configured-skill', 'completed', $4, $5) RETURNING id
	`, task, part, project, run, trigger).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func seedRunnerHistoryTelemetry(t *testing.T, pool *pgxpool.Pool, run, dispatch int64, at time.Time, actor, profile, skill string, duration int64, ledger string) {
	t.Helper()
	mustExec(t, t.Context(), pool, `
		INSERT INTO run_telemetry (run_id, dispatch_id, task_id, part, created_at, actor_kind, runner_profile, skill_sha, duration_ms, ledger)
		VALUES ($1, $2, 'VRN-1057', 'R1', $3, $4, $5, $6, $7, $8::jsonb)
	`, run, dispatch, at, actor, profile, skill, duration, ledger)
}
