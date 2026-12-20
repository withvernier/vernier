package coordination_test

import (
	"fmt"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func TestCoordinatorRetryCapSurvivesUnrelatedHistory(t *testing.T) {
	f := newCoordinatorFixture(t)
	ctx := t.Context()
	c, q := f.app.coordination().CoordinatorEngine(), dbgen.New(f.app.db)
	taskID := f.createApprovedTask(t, "P1 · retry cap", []string{"pkg/a.go"})

	refresh := func() coordination.CoordinatorDispatch {
		t.Helper()
		status, err := c.Refresh(ctx, "test", 0)
		if err != nil {
			t.Fatal(err)
		}
		if status.ReadyCount != 1 || len(status.Dispatches) == 0 || status.Dispatches[0].Status != coordinator.DispatchPendingConfirm {
			t.Fatalf("expected one pending dispatch, ready=%d", status.ReadyCount)
		}
		return status.Dispatches[0]
	}
	finish := func(id int64, status string) {
		t.Helper()
		if _, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{ID: id, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	var part coordination.CoordinatorDispatch
	for range 2 {
		part = refresh()
		if _, err := c.ApproveDispatches(ctx, []int64{part.ID}, "codex"); err != nil {
			t.Fatal(err)
		}
		finish(part.ID, coordinator.DispatchFailed)
	}

	// With a global 256-row window, the older failure is lost at 255 and both at 256.
	for n := 1; n <= 256; n++ {
		other, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
			TaskKey: fmt.Sprintf("VRN-%d", 10000+n), PartKey: part.PartKey, PlanVersion: part.PlanVersion,
			Repo: part.Repo, Priority: int32(part.Priority), Paths: []byte("[]"),
		})
		if err != nil {
			t.Fatal(err)
		}
		finish(other.ID, coordinator.DispatchCompleted)
		if n >= 255 {
			if blocked, err := c.Dispatcher().PartRetryCapReached(ctx, q, part.TaskKey, part.PartKey, part.PlanVersion); err != nil || !blocked {
				t.Errorf("after %d other dispatches, cap reached=%t err=%v", n, blocked, err)
			}
		}
	}
	for _, key := range [][2]string{{part.TaskKey, "R2"}, {"VRN-10001", part.PartKey}} {
		if blocked, err := c.Dispatcher().PartRetryCapReached(ctx, q, key[0], key[1], part.PlanVersion); err != nil || blocked {
			t.Errorf("unrelated %s/%s: cap reached=%t err=%v", key[0], key[1], blocked, err)
		}
	}
	status, err := c.UpdateMode(ctx, coordination.CoordinatorModeRequest{Mode: coordinator.ModeArmed})
	if err != nil {
		t.Fatal(err)
	}
	if f.sup.startedCount() != 2 || status.ActiveCount != 0 || status.WaveUsed != 0 {
		t.Fatalf("unexpected retry: starts=%d active=%d wave_used=%d", f.sup.startedCount(), status.ActiveCount, status.WaveUsed)
	}

	if _, err := c.UpdateMode(ctx, coordination.CoordinatorModeRequest{Mode: coordinator.ModeSuggest}); err != nil {
		t.Fatal(err)
	}
	approveNextDispatchPlan(t, f, taskID)
	if next := refresh(); next.TaskKey != part.TaskKey || next.PartKey != part.PartKey || next.PlanVersion != 2 {
		t.Fatalf("expected same part under a fresh plan, got %+v", next)
	}
}
