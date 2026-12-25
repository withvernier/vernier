package coord

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
)

func TestFastFailureExcludesTimeoutStopAndLongRuns(t *testing.T) {
	start := time.Now()
	res := coordinator.RunResult{ExitCode: 1, StartedAt: start, EndedAt: start.Add(time.Second)}
	if !IsFastFailedDispatch(res, coordinator.DispatchFailed, false, time.Second) {
		t.Fatal("failed run at boundary not recognized")
	}
	if IsFastFailedDispatch(res, coordinator.DispatchFailed, true, time.Second) || IsFastFailedDispatch(res, coordinator.DispatchFailed, false, time.Millisecond) {
		t.Fatal("timeout or long run marked as fast failure")
	}
	res.Stopped = true
	if IsFastFailedDispatch(res, coordinator.DispatchFailed, false, 0) {
		t.Fatal("stopped run marked as fast failure")
	}
}

type fakeActiveSupervisor struct {
	Supervisor
	active map[int64]bool
}

func (s fakeActiveSupervisor) HasActiveDispatch(id int64) bool {
	return s.active[id]
}

func seedCleanupTaskAndRun(t *testing.T, pool *pgxpool.Pool, idx int, closed bool) (taskID, taskKey string, runID int64) {
	t.Helper()
	ctx := t.Context()
	if err := pool.QueryRow(ctx, `INSERT INTO task (id, kind, title, owner_id)
		VALUES (gen_random_uuid(), 'work', $1, 'user') RETURNING id::text`,
		fmt.Sprintf("Orphan cleanup task %d", idx)).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	var num int64
	if err := pool.QueryRow(ctx, `INSERT INTO item (task_id, repo, branch) VALUES ($1, 'repo', 'main') RETURNING number`,
		taskID).Scan(&num); err != nil {
		t.Fatal(err)
	}
	taskKey = fmt.Sprintf("VRN-%d", num)
	desktest.MustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, $2)`,
		taskID, fmt.Sprintf("sha256:cleanup-%d", idx))
	desktest.MustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'Cleanup test')`, taskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO plan_part (task_id, plan_rev, part, target_branches, required_checks)
		VALUES ($1, 1, 'R1', '{"repo":"main"}'::jsonb, '{}'::text[])`, taskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'R1', 1)`, taskID)

	if closed {
		if err := pool.QueryRow(ctx, `INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder, ended_at, outcome)
			VALUES ($1, 1, 'R1', $2, $3, repeat('a', 40), 'agent', now(), 'stopped') RETURNING id`,
			taskID, fmt.Sprintf("/tmp/wt-%d", idx), fmt.Sprintf("coord/wt-%d", idx)).Scan(&runID); err != nil {
			t.Fatal(err)
		}
		return taskID, taskKey, runID
	}
	if err := pool.QueryRow(ctx, `INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder)
		VALUES ($1, 1, 'R1', $2, $3, repeat('a', 40), 'agent') RETURNING id`,
		taskID, fmt.Sprintf("/tmp/wt-%d", idx), fmt.Sprintf("coord/wt-%d", idx)).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	return taskID, taskKey, runID
}

func insertCleanupDispatch(t *testing.T, pool *pgxpool.Pool, taskID, taskKey, status string, runID int64) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO coordinator_dispatch (
		task_id, task_key, task_title, part_key, plan_version, repo, priority,
		profile_id, holder, status, work_run_id
	) VALUES ($1, $2, 'title', 'R1', 1, 'repo', 1, 'codex', 'agent', $3, $4) RETURNING id`,
		taskID, taskKey, status, runID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestReconcileOrphansClosesTerminalOpenWorkRunsPG17(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()
	q := dbgen.New(pool)

	// 1. Terminal stopped dispatch with open work_run (must be closed in pass 2).
	t1, k1, run1 := seedCleanupTaskAndRun(t, pool, 1, false)
	d1 := insertCleanupDispatch(t, pool, t1, k1, coordinator.DispatchStopped, run1)

	// 2. Terminal failed dispatch with open work_run, but still active in supervisor (must be skipped).
	t2, k2, run2 := seedCleanupTaskAndRun(t, pool, 2, false)
	d2 := insertCleanupDispatch(t, pool, t2, k2, coordinator.DispatchFailed, run2)

	// 3. Terminal completed dispatch with already-closed work_run (must not be queried or stopped).
	t3, k3, run3 := seedCleanupTaskAndRun(t, pool, 3, true)
	_ = insertCleanupDispatch(t, pool, t3, k3, coordinator.DispatchCompleted, run3)

	// 4. Terminal skipped dispatch without work_run_id (must not be queried or stopped).
	t4, k4, _ := seedCleanupTaskAndRun(t, pool, 4, true)
	_ = insertCleanupDispatch(t, pool, t4, k4, coordinator.DispatchSkipped, 0)

	// 5. Active running dispatch with open work_run (pass 1 marks stopped and calls stopRun once;
	// simulating stopRun failure leaving work_run open so pass 2 does not duplicate within the same call,
	// and a subsequent restart heals the split-brain).
	t5, k5, run5 := seedCleanupTaskAndRun(t, pool, 5, false)
	d5 := insertCleanupDispatch(t, pool, t5, k5, coordinator.DispatchRunning, run5)

	rows, err := q.CoordinatorListTerminalDispatchesWithOpenWorkRun(ctx)
	if err != nil {
		t.Fatalf("CoordinatorListTerminalDispatchesWithOpenWorkRun: %v", err)
	}
	gotQueryIDs := make([]int64, 0, len(rows))
	for _, r := range rows {
		gotQueryIDs = append(gotQueryIDs, r.ID)
	}
	if !slices.Equal(gotQueryIDs, []int64{d1, d2}) {
		t.Fatalf("query returned dispatch IDs %v, want [%d %d]", gotQueryIDs, d1, d2)
	}

	sup := fakeActiveSupervisor{active: map[int64]bool{d2: true}}
	var terminated, interrupted, stopped []int64
	ReconcileOrphansWithTelemetry(
		ctx,
		q,
		func() Supervisor { return sup },
		func(_ context.Context, row dbgen.CoordinatorDispatch) { terminated = append(terminated, row.ID) },
		func(_ context.Context, row dbgen.CoordinatorDispatch) {
			stopped = append(stopped, row.WorkRunID)
			// Close run1 on first attempt; leave run5 open to simulate failed stopRun on first restart.
			if row.WorkRunID == run1 {
				desktest.MustExec(t, ctx, pool, `UPDATE work_run SET ended_at = now(), outcome = 'stopped' WHERE id = $1`, row.WorkRunID)
			}
		},
		func(_ context.Context, row dbgen.CoordinatorDispatch, _ string) { interrupted = append(interrupted, row.ID) },
	)

	if !slices.Equal(terminated, []int64{d5}) {
		t.Fatalf("terminated = %v, want [%d]", terminated, d5)
	}
	if !slices.Equal(interrupted, []int64{d5}) {
		t.Fatalf("interrupted = %v, want [%d]", interrupted, d5)
	}
	if !slices.Equal(stopped, []int64{run5, run1}) {
		t.Fatalf("first pass stopped work_runs = %v, want [%d %d]", stopped, run5, run1)
	}

	// Simulate next vrn-desk restart: d5 is now terminal (stopped) in DB while run5 is still open.
	// Pass 2 must pick up d5/run5 and close it without re-terminating or re-recording telemetry.
	terminated, interrupted, stopped = nil, nil, nil
	ReconcileOrphansWithTelemetry(
		ctx,
		q,
		func() Supervisor { return sup },
		func(_ context.Context, row dbgen.CoordinatorDispatch) { terminated = append(terminated, row.ID) },
		func(_ context.Context, row dbgen.CoordinatorDispatch) {
			stopped = append(stopped, row.WorkRunID)
			desktest.MustExec(t, ctx, pool, `UPDATE work_run SET ended_at = now(), outcome = 'stopped' WHERE id = $1`, row.WorkRunID)
		},
		func(_ context.Context, row dbgen.CoordinatorDispatch, _ string) { interrupted = append(interrupted, row.ID) },
	)

	if len(terminated) != 0 || len(interrupted) != 0 {
		t.Fatalf("second restart unexpectedly terminated=%v interrupted=%v", terminated, interrupted)
	}
	if !slices.Equal(stopped, []int64{run5}) {
		t.Fatalf("second restart stopped work_runs = %v, want [%d]", stopped, run5)
	}

	// Third restart: run1 and run5 are closed, d2 is still active in supervisor -> nothing stopped.
	stopped = nil
	ReconcileOrphansWithTelemetry(
		ctx,
		q,
		func() Supervisor { return sup },
		func(context.Context, dbgen.CoordinatorDispatch) {},
		func(_ context.Context, row dbgen.CoordinatorDispatch) { stopped = append(stopped, row.WorkRunID) },
		nil,
	)
	if len(stopped) != 0 {
		t.Fatalf("third restart unexpectedly stopped work_runs = %v", stopped)
	}
}

func insertCleanupWorkRun(t *testing.T, pool *pgxpool.Pool, taskID, holder, root, branch string, closed bool, parentRunID *int64) int64 {
	t.Helper()
	var runID int64
	if closed {
		if err := pool.QueryRow(t.Context(), `INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder, ended_at, outcome, parent_run_id)
			VALUES ($1, 1, 'R1', $2, $3, repeat('a', 40), $4, now(), 'stopped', $5) RETURNING id`,
			taskID, root, branch, holder, parentRunID).Scan(&runID); err != nil {
			t.Fatal(err)
		}
		return runID
	}
	if err := pool.QueryRow(t.Context(), `INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder, parent_run_id)
		VALUES ($1, 1, 'R1', $2, $3, repeat('a', 40), $4, $5) RETURNING id`,
		taskID, root, branch, holder, parentRunID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	return runID
}

func insertCleanupDispatchWithHolder(t *testing.T, pool *pgxpool.Pool, taskID, taskKey, holder, status string, runID int64) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO coordinator_dispatch (
		task_id, task_key, task_title, part_key, plan_version, repo, priority,
		profile_id, holder, status, work_run_id
	) VALUES ($1, $2, 'title', 'R1', 1, 'repo', 1, 'codex', $3, $4, $5) RETURNING id`,
		taskID, taskKey, holder, status, runID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestReconcileOrphansClosesRecreatedWorkRunByTaskPartHolderPG17(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()
	q := dbgen.New(pool)

	// 1. Terminal dispatch whose worker ran stop+start: old run closed, new run open with same (task_id, part, holder).
	t1, k1, run1Old := seedCleanupTaskAndRun(t, pool, 11, true)
	desktest.MustExec(t, ctx, pool, `UPDATE work_run SET holder = 'worker-recreate-1' WHERE id = $1`, run1Old)
	run1New := insertCleanupWorkRun(t, pool, t1, "worker-recreate-1", "/tmp/wt-11-new", "coord/wt-11-new", false, nil)
	_ = insertCleanupWorkRun(t, pool, t1, "worker-recreate-1", "/tmp/wt-11-child", "coord/wt-11-child", false, &run1New)
	d1 := insertCleanupDispatchWithHolder(t, pool, t1, k1, "worker-recreate-1", coordinator.DispatchCompleted, run1Old)

	// 2. Active dispatch whose worker ran stop+start before vrn-desk restart (not in supervisor).
	t2, k2, run2Old := seedCleanupTaskAndRun(t, pool, 12, true)
	desktest.MustExec(t, ctx, pool, `UPDATE work_run SET holder = 'worker-recreate-2' WHERE id = $1`, run2Old)
	run2New := insertCleanupWorkRun(t, pool, t2, "worker-recreate-2", "/tmp/wt-12-new", "coord/wt-12-new", false, nil)
	d2 := insertCleanupDispatchWithHolder(t, pool, t2, k2, "worker-recreate-2", coordinator.DispatchRunning, run2Old)

	// 3. Old failed dispatch + live active retry with same (task_id, part, holder): open run must NOT be closed.
	t3, k3, run3Old := seedCleanupTaskAndRun(t, pool, 13, true)
	desktest.MustExec(t, ctx, pool, `UPDATE work_run SET holder = 'worker-retry-3' WHERE id = $1`, run3Old)
	_ = insertCleanupDispatchWithHolder(t, pool, t3, k3, "worker-retry-3", coordinator.DispatchFailed, run3Old)
	run3Active := insertCleanupWorkRun(t, pool, t3, "worker-retry-3", "/tmp/wt-13-retry", "coord/wt-13-retry", false, nil)
	d3Active := insertCleanupDispatchWithHolder(t, pool, t3, k3, "worker-retry-3", coordinator.DispatchRunning, run3Active)

	// 4. Terminal dispatch + open work_run owned by a different holder on the same (task_id, part): must NOT be closed.
	t4, k4, run4Old := seedCleanupTaskAndRun(t, pool, 14, true)
	desktest.MustExec(t, ctx, pool, `UPDATE work_run SET holder = 'worker-old-4' WHERE id = $1`, run4Old)
	_ = insertCleanupDispatchWithHolder(t, pool, t4, k4, "worker-old-4", coordinator.DispatchStopped, run4Old)
	_ = insertCleanupWorkRun(t, pool, t4, "other-holder-4", "/tmp/wt-14-other", "coord/wt-14-other", false, nil)

	// Verify CoordinatorListOpenWorkRunsByTaskPartHolder returns only root open work_run for (t1, R1, worker-recreate-1).
	openForHolder, err := q.CoordinatorListOpenWorkRunsByTaskPartHolder(ctx, dbgen.CoordinatorListOpenWorkRunsByTaskPartHolderParams{
		TaskID: t1, Part: "R1", Holder: "worker-recreate-1",
	})
	if err != nil {
		t.Fatalf("CoordinatorListOpenWorkRunsByTaskPartHolder: %v", err)
	}
	if !slices.Equal(openForHolder, []int64{run1New}) {
		t.Fatalf("openForHolder = %v, want [%d]", openForHolder, run1New)
	}

	// Before reconcile, only d1 -> run1New should be returned as terminal orphan (d2 is still running, d3Active protects run3Active, t4 has another holder).
	rows, err := q.CoordinatorListTerminalDispatchesWithOpenWorkRun(ctx)
	if err != nil {
		t.Fatalf("CoordinatorListTerminalDispatchesWithOpenWorkRun: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != d1 || rows[0].WorkRunID != run1New {
		t.Fatalf("unexpected terminal orphan rows: %+v (want dispatch=%d run=%d)", rows, d1, run1New)
	}

	sup := fakeActiveSupervisor{active: map[int64]bool{d3Active: true}}
	var terminated, stopped []int64
	ReconcileOrphansWithTelemetry(
		ctx,
		q,
		func() Supervisor { return sup },
		func(_ context.Context, row dbgen.CoordinatorDispatch) { terminated = append(terminated, row.ID) },
		func(_ context.Context, row dbgen.CoordinatorDispatch) {
			stopped = append(stopped, row.WorkRunID)
			desktest.MustExec(t, ctx, pool, `UPDATE work_run SET ended_at = now(), outcome = 'stopped' WHERE id = $1 AND ended_at IS NULL`, row.WorkRunID)
		},
		nil,
	)

	if !slices.Equal(terminated, []int64{d2}) {
		t.Fatalf("terminated = %v, want [%d]", terminated, d2)
	}
	// Pass 1 stops d2's recorded run2Old, then Pass 2 discovers and stops both recreated runs: run1New (for d1) and run2New (for newly stopped d2).
	if !slices.Equal(stopped, []int64{run2Old, run1New, run2New}) {
		t.Fatalf("stopped work_runs = %v, want [%d %d %d]", stopped, run2Old, run1New, run2New)
	}

	// Verify run3Active is still open while run1New and run2New are closed.
	var openCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM work_run WHERE id IN ($1, $2) AND ended_at IS NULL`, run1New, run2New).Scan(&openCount); err != nil {
		t.Fatal(err)
	}
	if openCount != 0 {
		t.Fatalf("recreated work_runs still open: %d", openCount)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM work_run WHERE id = $1 AND ended_at IS NULL`, run3Active).Scan(&openCount); err != nil {
		t.Fatal(err)
	}
	if openCount != 1 {
		t.Fatalf("active retry work_run was unexpectedly closed")
	}
}
