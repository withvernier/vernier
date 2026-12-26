package coord

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestSyncCompatibleSupersede(t *testing.T) {
	for _, tt := range []struct {
		name        string
		status      string
		plan        int64
		wantStatus  string
		wantStopped []int64
		wantStarted []int64
	}{
		{"stale running frees the slot in the same tick", coordinator.DispatchRunning, 1, coordinator.DispatchStopped, []int64{1}, []int64{2}},
		{"current running stays active", coordinator.DispatchRunning, 2, coordinator.DispatchRunning, nil, nil},
		{"pending confirmation is reused", coordinator.DispatchPendingConfirm, 1, coordinator.DispatchRunning, nil, []int64{1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := &planSupersedeDB{t: t, dispatches: []dbgen.CoordinatorDispatch{{
				ID: 1, TaskKey: "APP-1", PartKey: "R1", Repo: "repo", PlanVersion: tt.plan, Status: tt.status,
			}}}
			var stopped, started []int64
			d := Dispatcher{
				Runtime: dispatchTimeoutRuntime{},
				Supervisor: planSupersedeSupervisor{
					dispatchTimeoutSupervisor: dispatchTimeoutSupervisor{start: func(_ context.Context, dispatch coordinator.Dispatch) error {
						if dispatch.PlanVersion != 2 || dispatch.Status != coordinator.DispatchQueued {
							t.Fatalf("started dispatch = %+v, want queued plan v2", dispatch)
						}
						started = append(started, dispatch.ID)
						db.dispatches[dispatch.ID-1].Status = coordinator.DispatchRunning
						return nil
					}},
					stop: func(_ context.Context, id int64) error {
						stopped = append(stopped, id)
						return nil
					},
				},
			}
			settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 1, DefaultProfile: "codex"}
			parts := []schedule.Part{{Task: "APP-1", Part: "R1", Repo: "repo", Plan: 2}}
			changed, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, parts, nil, "refresh", 1)
			if err != nil || !changed {
				t.Fatalf("SyncCompatible changed = %v, error = %v", changed, err)
			}
			if !slices.Equal(stopped, tt.wantStopped) || !slices.Equal(started, tt.wantStarted) {
				t.Fatalf("stopped %v, started %v, want stopped %v, started %v", stopped, started, tt.wantStopped, tt.wantStarted)
			}
			row := db.dispatches[0]
			if row.Status != tt.wantStatus {
				t.Fatalf("original dispatch status = %q, want %q", row.Status, tt.wantStatus)
			}
			if tt.wantStatus == coordinator.DispatchStopped && !strings.Contains(row.ErrorMessage, "superseded by plan v2") {
				t.Fatalf("original dispatch error message = %q, want replacement plan v2", row.ErrorMessage)
			}
		})
	}
}

func TestSupersedeWithoutSupervisor(t *testing.T) {
	db := &planSupersedeDB{t: t, dispatches: []dbgen.CoordinatorDispatch{
		{ID: 1, TaskKey: "APP-1", PartKey: "old", Repo: "repo", PlanVersion: 0, Status: coordinator.DispatchQueued},
		{ID: 2, TaskKey: "APP-1", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchStalled},
		{ID: 3, TaskKey: "APP-1", PartKey: "R2", Repo: "repo", PlanVersion: 3, Status: coordinator.DispatchRunning},
		{ID: 4, TaskKey: "APP-1", PartKey: "R3", Repo: "other", PlanVersion: 1, Status: coordinator.DispatchRunning},
		{ID: 5, TaskKey: "APP-2", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchRunning},
	}}
	parts := []schedule.Part{
		{Task: "APP-1", Part: "R1", Repo: " repo ", Plan: 2},
		{Task: "APP-1", Part: "R3", Repo: "other", Plan: 4},
		{Task: "APP-2", Part: "R1", Repo: "repo", Plan: 0},
	}
	q := dbgen.New(db)
	for _, wantChanged := range []bool{true, false} {
		changed, err := supersedeStalePlanDispatches(t.Context(), q, nil, parts, "repo")
		if err != nil || changed != wantChanged {
			t.Fatalf("supersede changed = %v, error = %v, want changed = %v", changed, err, wantChanged)
		}
	}
	want := []string{coordinator.DispatchStopped, coordinator.DispatchStopped, coordinator.DispatchRunning, coordinator.DispatchRunning, coordinator.DispatchRunning}
	for i, row := range db.dispatches {
		if row.Status != want[i] {
			t.Errorf("dispatch %d status = %q, want %q", row.ID, row.Status, want[i])
		}
	}
	if db.finishes != 2 {
		t.Fatalf("finished %d dispatches across two calls, want 2", db.finishes)
	}
}

func TestSupersedeFinishesAfterRefreshCancellation(t *testing.T) {
	var changed bool
	var err error
	var status string
	var recycled []recycledWorktreeCall
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var stopCtx context.Context
		sup := planSupersedeSupervisor{
			stop: func(ctx context.Context, _ int64) error {
				stopCtx = ctx
				cancel()
				checkDispatchTimeout(t, ctx, supersedeStopTimeout)
				return nil
			},
			recycle: func(ctx context.Context, repoKey, wtPath, branch string) bool {
				checkDispatchTimeout(t, ctx, CleanupGitTimeout)
				recycled = append(recycled, recycledWorktreeCall{repo: repoKey, wtPath: wtPath, branch: branch})
				return true
			},
		}
		db := &planSupersedeDB{
			t: t,
			dispatches: []dbgen.CoordinatorDispatch{{
				ID: 1, TaskKey: "APP-1", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchRunning,
				WorktreePath: "/repo/.worktrees/wt-1", Branch: "coord/app-1-r1",
			}},
			beforeFinish: func(ctx context.Context) {
				if stopCtx.Err() != context.Canceled {
					t.Fatal("stop context is still active at finish")
				}
				checkDispatchTimeout(t, ctx, 5*time.Second)
			},
		}
		parts := []schedule.Part{{Task: "APP-1", Part: "R1", Repo: "repo", Plan: 2}}
		changed, err = supersedeStalePlanDispatches(ctx, dbgen.New(db), sup, parts, "repo")
		status = db.dispatches[0].Status
	})
	if err != nil || !changed || status != coordinator.DispatchStopped {
		t.Fatalf("supersede changed = %v, error = %v, status = %q", changed, err, status)
	}
	wantRecycled := []recycledWorktreeCall{{repo: "repo", wtPath: "/repo/.worktrees/wt-1", branch: "coord/app-1-r1"}}
	if !slices.Equal(recycled, wantRecycled) {
		t.Fatalf("recycled = %+v, want %+v", recycled, wantRecycled)
	}
}

func TestSupersedeFromApprovedTasksWhenCompatibleEmpty(t *testing.T) {
	db := &planSupersedeDB{t: t, dispatches: []dbgen.CoordinatorDispatch{
		{ID: 1, TaskKey: "APP-1", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchRunning, WorktreePath: "/repo/.worktrees/wt-1", Branch: "coord/app-1-r1"},
		{ID: 2, TaskKey: "APP-2", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchRunning, WorktreePath: "/repo/.worktrees/wt-2", Branch: "coord/app-2-r1"},
		{ID: 3, TaskKey: "APP-3", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchRunning, WorktreePath: "/repo/.worktrees/wt-3", Branch: "coord/app-3-r1"},
		{ID: 4, TaskKey: "APP-4", PartKey: "R1", Repo: "other", PlanVersion: 1, Status: coordinator.DispatchRunning, WorktreePath: "/other/.worktrees/wt-4", Branch: "coord/app-4-r1"},
		{ID: 5, TaskKey: "APP-5", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchQueued},
	}}
	var stopped []int64
	var recycled []recycledWorktreeCall
	sup := planSupersedeSupervisor{
		stop: func(_ context.Context, id int64) error {
			stopped = append(stopped, id)
			return nil
		},
		recycle: func(_ context.Context, repoKey, wtPath, branch string) bool {
			recycled = append(recycled, recycledWorktreeCall{repo: repoKey, wtPath: wtPath, branch: branch})
			return true
		},
	}
	taskByKey := map[string]schedule.Task{
		"APP-1": {Repo: "repo", Plan: 2, Verdict: "approve", State: "results_due"},
		"APP-2": {Repo: "repo", Plan: 3, Verdict: "return", State: "plan_due"},
		"APP-3": {Repo: "repo", Plan: 4, Verdict: "approve", Kind: "group"},
		"APP-4": {Repo: "other", Plan: 2, Verdict: "approve", State: "results_due"},
		"APP-5": {Repo: " repo ", Plan: 2, Verdict: "approve", State: "results_due"},
	}

	changed, err := supersedeStalePlanDispatches(t.Context(), dbgen.New(db), sup, nil, "repo", taskByKey)
	if err != nil || !changed {
		t.Fatalf("supersede changed = %v, error = %v", changed, err)
	}
	if !slices.Equal(stopped, []int64{1, 5}) {
		t.Fatalf("stopped = %v, want [1 5]", stopped)
	}
	wantStatuses := []string{
		coordinator.DispatchStopped,
		coordinator.DispatchRunning,
		coordinator.DispatchRunning,
		coordinator.DispatchRunning,
		coordinator.DispatchStopped,
	}
	for i, row := range db.dispatches {
		if row.Status != wantStatuses[i] {
			t.Errorf("dispatch %d status = %q, want %q", row.ID, row.Status, wantStatuses[i])
		}
	}
	wantRecycled := []recycledWorktreeCall{{repo: "repo", wtPath: "/repo/.worktrees/wt-1", branch: "coord/app-1-r1"}}
	if !slices.Equal(recycled, wantRecycled) {
		t.Fatalf("recycled = %+v, want %+v", recycled, wantRecycled)
	}
}

func TestSupersedeRecyclesWorktreeUnlessSharedWithActive(t *testing.T) {
	db := &planSupersedeDB{t: t, dispatches: []dbgen.CoordinatorDispatch{
		{ID: 1, TaskKey: "APP-1", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchRunning, WorktreePath: "/repo/.worktrees/wt-shared", Branch: "coord/old"},
		{ID: 2, TaskKey: "APP-1", PartKey: "R1", Repo: "repo", PlanVersion: 2, Status: coordinator.DispatchRunning, WorktreePath: "/repo/.worktrees/wt-shared", Branch: "coord/new"},
		{ID: 3, TaskKey: "APP-2", PartKey: "R1", Repo: "repo", PlanVersion: 1, Status: coordinator.DispatchStalled, WorktreePath: "/repo/.worktrees/wt-stale", Branch: "coord/stale"},
	}}
	var recycled []recycledWorktreeCall
	sup := planSupersedeSupervisor{
		stop: func(context.Context, int64) error { return nil },
		recycle: func(_ context.Context, repoKey, wtPath, branch string) bool {
			recycled = append(recycled, recycledWorktreeCall{repo: repoKey, wtPath: wtPath, branch: branch})
			return true
		},
	}
	taskByKey := map[string]schedule.Task{
		"APP-1": {Repo: "repo", Plan: 2, Verdict: "approve"},
		"APP-2": {Repo: "repo", Plan: 2, Verdict: "approve"},
	}

	changed, err := supersedeStalePlanDispatches(t.Context(), dbgen.New(db), sup, nil, "repo", taskByKey)
	if err != nil || !changed {
		t.Fatalf("supersede changed = %v, error = %v", changed, err)
	}
	if db.dispatches[0].Status != coordinator.DispatchStopped || db.dispatches[1].Status != coordinator.DispatchRunning || db.dispatches[2].Status != coordinator.DispatchStopped {
		t.Fatalf("unexpected statuses: %q, %q, %q", db.dispatches[0].Status, db.dispatches[1].Status, db.dispatches[2].Status)
	}
	wantRecycled := []recycledWorktreeCall{{repo: "repo", wtPath: "/repo/.worktrees/wt-stale", branch: "coord/stale"}}
	if !slices.Equal(recycled, wantRecycled) {
		t.Fatalf("recycled = %+v, want %+v", recycled, wantRecycled)
	}
}

type recycledWorktreeCall struct {
	repo   string
	wtPath string
	branch string
}

type planSupersedeSupervisor struct {
	dispatchTimeoutSupervisor
	stop    func(context.Context, int64) error
	recycle func(context.Context, string, string, string) bool
}

func (s planSupersedeSupervisor) StopDispatch(ctx context.Context, id int64) error {
	return s.stop(ctx, id)
}

func (s planSupersedeSupervisor) RecycleDispatchWorktree(ctx context.Context, repoKey, wtPath, branch string) bool {
	if s.recycle == nil {
		return false
	}
	return s.recycle(ctx, repoKey, wtPath, branch)
}

type planSupersedeDB struct {
	dbgen.DBTX
	t            *testing.T
	dispatches   []dbgen.CoordinatorDispatch
	finishes     int
	beforeFinish func(context.Context)
}

func (db *planSupersedeDB) Query(ctx context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if !strings.HasPrefix(sql, "-- name: CoordinatorListActiveDispatches ") {
		db.t.Fatalf("unexpected query %q", sql)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows := &planSupersedeRows{}
	for _, row := range db.dispatches {
		if row.Status != coordinator.DispatchStopped {
			rows.pending = append(rows.pending, row)
		}
	}
	return rows, nil
}

func (db *planSupersedeDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return dispatchTimeoutRow(func(dest ...any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " :")
		switch name {
		case "CoordinatorCountRunningDispatches":
			var count int32
			for _, row := range db.dispatches {
				switch row.Status {
				case coordinator.DispatchQueued, coordinator.DispatchRunning, coordinator.DispatchStalled:
					count++
				}
			}
			*dest[0].(*int32) = count
		case "CoordinatorHasSkippedForPlan", "CoordinatorCountFailedForPlan", "CoordinatorIncrementWaveUsed":
			// These tests use the zero values for skips, failures and the wave budget.
		case "CoordinatorUpsertPendingDispatch":
			task, part, version := args[1].(string), args[3].(string), args[4].(int64)
			for i := range db.dispatches {
				row := &db.dispatches[i]
				if row.TaskKey == task && row.PartKey == part && row.Status != coordinator.DispatchStopped {
					if row.Status == coordinator.DispatchPendingConfirm {
						row.PlanVersion = version
					}
					scanSupersedeDispatch(dest, *row)
					return nil
				}
			}
			row := dbgen.CoordinatorDispatch{
				ID: int64(len(db.dispatches) + 1), TaskKey: task, PartKey: part, PlanVersion: version,
				Repo: args[5].(string), Status: coordinator.DispatchPendingConfirm,
			}
			db.dispatches = append(db.dispatches, row)
			scanSupersedeDispatch(dest, row)
		case "CoordinatorApproveDispatch":
			row := &db.dispatches[args[0].(int64)-1]
			if row.Status != coordinator.DispatchPendingConfirm {
				db.t.Fatalf("approval for dispatch %d in status %q", row.ID, row.Status)
			}
			row.Status = coordinator.DispatchQueued
			scanSupersedeDispatch(dest, *row)
		case "CoordinatorFinishDispatch":
			if db.beforeFinish != nil {
				db.beforeFinish(ctx)
			}
			row := &db.dispatches[args[0].(int64)-1]
			row.Status, row.ErrorMessage = args[1].(string), args[3].(string)
			db.finishes++
			scanSupersedeDispatch(dest, *row)
		default:
			db.t.Fatalf("unexpected query %q", name)
		}
		return nil
	})
}

type planSupersedeRows struct {
	pgx.Rows
	pending []dbgen.CoordinatorDispatch
}

func (*planSupersedeRows) Close()       {}
func (*planSupersedeRows) Err() error   { return nil }
func (r *planSupersedeRows) Next() bool { return len(r.pending) > 0 }

func (r *planSupersedeRows) Scan(dest ...any) error {
	scanSupersedeDispatch(dest, r.pending[0])
	r.pending = r.pending[1:]
	return nil
}

func scanSupersedeDispatch(dest []any, row dbgen.CoordinatorDispatch) {
	*dest[0].(*int64) = row.ID
	*dest[2].(*string) = row.TaskKey
	*dest[4].(*string) = row.PartKey
	*dest[5].(*int64) = row.PlanVersion
	*dest[6].(*string) = row.Repo
	*dest[10].(*string) = row.Status
	*dest[16].(*string) = row.Branch
	*dest[17].(*string) = row.WorktreePath
}
