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
