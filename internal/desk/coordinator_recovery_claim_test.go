package desk

import (
	"context"
	"errors"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
)

func TestCoordinatorResumeClaimConcurrentCancellationAndRetry(t *testing.T) {
	f, _, _ := newSupervisorFixture(t)
	ctx := t.Context()
	taskID := f.createApprovedTask(t, "Interrupted worker", []string{"pkg/a.go"})
	taskKey := lookupRecoveryTaskKey(t, ctx, f.app, taskID)
	q := dbgen.New(f.app.db)
	previous := seedInterruptedDispatch(t, ctx, q, taskID, taskKey, "Interrupted worker", 0,
		t.TempDir(), "coord/interrupted", "session-before-restart", false, 0)
	coord := &deskCoordinator{app: f.app}
	rev := f.currentRev(t)
	crash := crashdb.New(f.app.db)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if row, claimed, err := coord.claimAndInsertAutoResume(cancelled, previous, "agy", rev); !errors.Is(err, context.Canceled) || claimed || row.ID != 0 {
		t.Fatalf("cancelled claim returned row=%d claimed=%t err=%v", row.ID, claimed, err)
	}
	if got, err := crash.CrashGetDispatchResumedBy(ctx, previous.ID); err != nil || got != nil {
		t.Fatalf("cancelled claim changed predecessor: resumed by %v, err=%v", got, err)
	}

	type claimResult struct {
		row     dbgen.CoordinatorDispatch
		claimed bool
		err     error
	}
	start := make(chan struct{})
	results := make(chan claimResult, 2)
	for range cap(results) {
		go func() {
			<-start
			row, claimed, err := coord.claimAndInsertAutoResume(ctx, previous, "agy", rev)
			results <- claimResult{row: row, claimed: claimed, err: err}
		}()
	}
	close(start)
	var winner int64
	for range cap(results) {
		result := <-results
		if result.err != nil {
			t.Fatalf("concurrent claim: %v", result.err)
		}
		if result.claimed {
			if winner != 0 || result.row.ID == 0 {
				t.Fatalf("expected exactly one claimant, got IDs %d and %d", winner, result.row.ID)
			}
			winner = result.row.ID
		} else if result.row.ID != 0 {
			t.Fatalf("losing claimant returned row %d", result.row.ID)
		}
	}
	if winner == 0 {
		t.Fatal("neither claimant succeeded")
	}
	if row, claimed, err := coord.claimAndInsertAutoResume(ctx, previous, "agy", rev); err != nil || claimed || row.ID != 0 {
		t.Fatalf("repeated claim returned row=%d claimed=%t err=%v", row.ID, claimed, err)
	}
	if got, err := crash.CrashGetDispatchResumedBy(ctx, previous.ID); err != nil || got == nil || *got != winner {
		t.Fatalf("expected predecessor linked to winner %d, got %v, err=%v", winner, got, err)
	}
	if row, err := q.CoordinatorGetDispatchByID(ctx, winner); err != nil || row.ProviderSessionID != previous.ProviderSessionID || row.WorktreePath != previous.WorktreePath {
		t.Fatalf("winner must retain worktree and session after losing claims roll back: %+v, err=%v", row, err)
	}
}

func TestCoordinatorResumeClaimRejectsStaleRevisionAndPlan(t *testing.T) {
	f, _, _ := newSupervisorFixture(t)
	ctx := t.Context()
	taskID := f.createApprovedTask(t, "Interrupted worker", []string{"pkg/a.go"})
	taskKey := lookupRecoveryTaskKey(t, ctx, f.app, taskID)
	q := dbgen.New(f.app.db)
	previous := seedInterruptedDispatch(t, ctx, q, taskID, taskKey, "Interrupted worker", 0,
		t.TempDir(), "coord/interrupted", "session-before-restart", false, 0)
	coord := &deskCoordinator{app: f.app}
	rev := f.currentRev(t)
	f.createApprovedTask(t, "Another decision changed the snapshot", []string{"pkg/b.go"})

	if row, claimed, err := coord.claimAndInsertAutoResume(ctx, previous, "agy", rev); !errors.Is(err, stale) || claimed || row.ID != 0 {
		t.Fatalf("outdated snapshot returned row=%d claimed=%t err=%v", row.ID, claimed, err)
	}
	outdated := previous
	outdated.PlanVersion++
	if row, claimed, err := coord.claimAndInsertAutoResume(ctx, outdated, "agy", f.currentRev(t)); !errors.Is(err, stale) || claimed || row.ID != 0 {
		t.Fatalf("outdated plan returned row=%d claimed=%t err=%v", row.ID, claimed, err)
	}
	if got, err := crashdb.New(f.app.db).CrashGetDispatchResumedBy(ctx, previous.ID); err != nil || got != nil {
		t.Fatalf("outdated admission changed predecessor: resumed by %v, err=%v", got, err)
	}
}
