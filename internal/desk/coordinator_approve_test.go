package desk

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

const approveDispatchesPath = "/api/coordinator/dispatches/approve"

func pendingPair(t *testing.T, maxParallel int) (*coordTestFixture, []int64) {
	t.Helper()
	f := newCoordinatorFixture(t)
	f.createApprovedTask(t, "P1 · task A", []string{"pkg/a.go"})
	f.createApprovedTask(t, "P1 · task B", []string{"pkg/b.go"})
	status, err := f.app.coordinatorEngine().updateMode(t.Context(), CoordinatorModeRequest{Mode: coordinator.ModeSuggest, MaxParallel: &maxParallel})
	if err != nil || status.ReadyCount != 2 || status.ActiveCount != 0 {
		t.Fatalf("expected two pending dispatches: %+v, %v", status, err)
	}
	return f, []int64{status.Dispatches[0].ID, status.Dispatches[1].ID}
}

func TestCoordinatorApproveBatchRejectsBeforeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name        string
		limit, code int
	}{
		{"over capacity", 1, http.StatusBadRequest},
		{"missing id", 2, http.StatusNotFound},
		{"duplicate id", 2, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ids := pendingPair(t, tc.limit)
			switch tc.name {
			case "missing id":
				ids[1] = -1
			case "duplicate id":
				ids[1] = ids[0]
			}
			rec := f.doOperator(t, http.MethodPost, approveDispatchesPath, CoordinatorApproveRequest{IDs: ids, ProfileID: "codex"})
			after := f.getStatus(t)
			if rec.Code != tc.code || f.sup.startedCount() != 0 || after.ActiveCount != 0 || after.ReadyCount != 2 {
				t.Fatalf("HTTP %d %s, started=%d active=%d ready=%d", rec.Code, rec.Body.String(), f.sup.startedCount(), after.ActiveCount, after.ReadyCount)
			}
		})
	}
}

type mixedLaunchSupervisor struct {
	*stubCoordinatorSupervisor
	q      *dbgen.Queries
	failID int64
}

func (s mixedLaunchSupervisor) StartDispatch(ctx context.Context, d CoordinatorDispatch, _ coordinator.RunnerProfile) error {
	if d.ID == s.failID {
		return errors.New("runner unavailable")
	}
	_, err := s.q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{ID: d.ID})
	return err
}

func TestCoordinatorApproveBatchReturnsActualOutcomes(t *testing.T) {
	f, ids := pendingPair(t, 2)
	f.app.SetCoordinatorSupervisor(mixedLaunchSupervisor{f.sup, dbgen.New(f.app.db), ids[1]})
	var result CoordinatorDispatchesResponse
	f.mustOperatorJSON(t, http.MethodPost, approveDispatchesPath, CoordinatorApproveRequest{IDs: ids, ProfileID: "codex"}, &result)
	rows := result.Dispatches
	if len(rows) != 2 || rows[0].ID != ids[0] || rows[0].Status != coordinator.DispatchRunning ||
		rows[1].ID != ids[1] || rows[1].Status != coordinator.DispatchFailed || rows[1].ErrorMessage != "runner unavailable" {
		t.Fatalf("missing launch outcomes: %+v", rows)
	}
}

func TestCoordinatorApproveBatchConcurrentLastSlot(t *testing.T) {
	f, ids := pendingPair(t, 1)
	c := f.app.coordinatorEngine()
	results := make(chan error, len(ids))
	for _, id := range ids {
		go func() {
			_, err := c.approveDispatches(t.Context(), []int64{id}, "codex")
			results <- err
		}()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) || f.sup.startedCount() != 1 {
		t.Fatalf("expected one launch, got %d (errors %v, %v)", f.sup.startedCount(), a, b)
	}
}

type cancelLaunchSupervisor struct {
	*stubCoordinatorSupervisor
	cancel context.CancelFunc
}

func (s cancelLaunchSupervisor) StartDispatch(ctx context.Context, d CoordinatorDispatch, p coordinator.RunnerProfile) error {
	s.cancel()
	return s.stubCoordinatorSupervisor.StartDispatch(ctx, d, p)
}

func TestCoordinatorApproveBatchCancellationReleasesUnusedSlots(t *testing.T) {
	f, ids := pendingPair(t, 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.app.SetCoordinatorSupervisor(cancelLaunchSupervisor{f.sup, cancel})
	rows, err := f.app.coordinatorEngine().approveDispatches(ctx, ids, "codex")
	if err != nil || len(rows) != 2 || rows[0].Status != coordinator.DispatchQueued ||
		rows[1].Status != coordinator.DispatchFailed || f.sup.startedCount() != 1 || f.getStatus(t).ActiveCount != 1 {
		t.Fatalf("unreported start or stranded reservation: %+v, %v", rows, err)
	}
}
