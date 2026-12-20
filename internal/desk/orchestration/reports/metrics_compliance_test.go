package reports_test

import (
	"fmt"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/observability"
)

func TestComplianceMetricsFromDeskDB(t *testing.T) {
	ctx := t.Context()

	var nilApp *App
	if got, err := reportsFor(nilApp).Metrics.Compliance(ctx, time.Time{}); err != nil || got != (observability.ComplianceMetrics{}) {
		t.Fatalf("nil app computeComplianceMetrics = %+v, err=%v", got, err)
	}

	pool, _ := initTempPGPool(t, "ctx-compliance-")
	app := &App{db: pool, project: "vernier-test"}
	if _, err := migrationsFor(app).migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	now := time.Now().UTC()
	task1ID := "66666666-6666-6666-6666-666666666601"
	task2ID := "66666666-6666-6666-6666-666666666602"

	seedTask := func(taskID, title string) int {
		t.Helper()
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', $2, 'local')`, taskID, title)
		var number int
		if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, 'vernier-test', 'main') RETURNING number`, taskID).Scan(&number); err != nil {
			t.Fatalf("insert item: %v", err)
		}
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'part 1')`, taskID)
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'sha256:plan')`, taskID)
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', '{"vernier-test":"main"}'::jsonb)`, taskID)
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)`, taskID)
		var planReq int64
		if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, requested_at) VALUES ($1, 1, NULL, 'local', 'agent', 'sha256:plan', $2) RETURNING id`, taskID, now.Add(-2*time.Hour)).Scan(&planReq); err != nil {
			t.Fatalf("insert plan req: %v", err)
		}
		mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok', $2)`, planReq, now.Add(-110*time.Minute))
		return number
	}

	num1 := seedTask(task1ID, "Compliance task 1")
	num2 := seedTask(task2ID, "Compliance task 2")

	// Task 1 R1: two starts (run1 returned + run2 approved) -> 1 repeated start part, 1 return.
	var req1a, req1b, run1a, run1b int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:1a', '{"vernier-test":"aaa1"}'::jsonb, $2) RETURNING id`, task1ID, now.Add(-90*time.Minute)).Scan(&req1a); err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'return', 'fix tests', $2)`, req1a, now.Add(-85*time.Minute))
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, started_at, ended_at, outcome, request_id) VALUES ($1, 1, 'R1', '/tmp/wt-1a', 'feat/1a', '0000000000000000000000000000000000000001', 'agent-1', $2, $3, 'submitted', $4) RETURNING id`, task1ID, now.Add(-100*time.Minute), now.Add(-90*time.Minute), req1a).Scan(&run1a); err != nil {
		t.Fatal(err)
	}

	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:1b', '{"vernier-test":"aaa2"}'::jsonb, $2) RETURNING id`, task1ID, now.Add(-60*time.Minute)).Scan(&req1b); err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'approve', 'ok', $2)`, req1b, now.Add(-55*time.Minute))
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, started_at, ended_at, outcome, request_id) VALUES ($1, 1, 'R1', '/tmp/wt-1b', 'feat/1b', '0000000000000000000000000000000000000001', 'agent-1', $2, $3, 'submitted', $4) RETURNING id`, task1ID, now.Add(-70*time.Minute), now.Add(-60*time.Minute), req1b).Scan(&run1b); err != nil {
		t.Fatal(err)
	}

	// Task 2 R1: one start (returned without friction) -> 0 repeated start, 1 uncovered return.
	var req2a, run2a int64
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits, requested_at) VALUES ($1, 1, 'R1', 'local', 'agent', 'sha256:2a', '{"vernier-test":"bbb1"}'::jsonb, $2) RETURNING id`, task2ID, now.Add(-40*time.Minute)).Scan(&req2a); err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, pool, `INSERT INTO ctx_next.decision(request_id, actor_id, verdict, reason, decided_at) VALUES ($1, 'local', 'return', 'missing check [l4_check_failed: exit_code=1]', $2)`, req2a, now.Add(-35*time.Minute))
	if err := pool.QueryRow(ctx, `INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, started_at, ended_at, outcome, request_id) VALUES ($1, 1, 'R1', '/tmp/wt-2a', 'feat/2a', '0000000000000000000000000000000000000001', 'agent-2', $2, $3, 'submitted', $4) RETURNING id`, task2ID, now.Add(-50*time.Minute), now.Add(-40*time.Minute), req2a).Scan(&run2a); err != nil {
		t.Fatal(err)
	}

	// Record friction only for Task 1 R1 (linked to run1a).
	q := dbgen.New(pool)
	if _, err := q.FrictionInsertReport(ctx, dbgen.FrictionInsertReportParams{
		ProjectKey:          "vernier-test",
		TaskKey:             fmt.Sprintf("VRN-%d", num1),
		PartKey:             "R1",
		RunID:               run1a,
		RunnerProfile:       "agy",
		SkillSha:            "sha-test",
		Category:            "slow_tests",
		Severity:            "med",
		Summary:             "Targeted test run needed",
		CorroborationStatus: FrictionUncorroborated,
		Column14:            []byte("[]"),
		Status:              FrictionStatusOpen,
	}); err != nil {
		t.Fatalf("insert friction report: %v", err)
	}
	_ = num2
	_ = run1b
	_ = run2a

	got, err := reportsFor(app).Metrics.Compliance(ctx, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("computeComplianceMetrics: %v", err)
	}
	if got.RepeatedStartParts != 1 || got.TotalReturns != 2 || got.ReturnsWithFriction != 1 || got.FrictionCoverageRatio != 0.5 {
		t.Fatalf("computeComplianceMetrics = %+v, want repeated=1 total_returns=2 with_friction=1 ratio=0.5", got)
	}
}
