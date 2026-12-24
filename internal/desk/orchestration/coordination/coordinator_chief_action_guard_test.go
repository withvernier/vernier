package coordination_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

func TestChiefActionGuard(t *testing.T) {
	t.Run("accepts current delegated reviews", func(t *testing.T) {
		for _, action := range []string{
			coordinator.GateActionApprovePlan, coordinator.GateActionApproveSubmit, coordinator.GateActionApproveCritical,
		} {
			t.Run(action, func(t *testing.T) {
				f, _, taskID, taskKey := setupChiefGateFixture(t)
				payload := prepareChiefClosedTaskGate(t, f, taskID, taskKey, action)
				chief := configureChiefActionGuard(t, f, taskKey, payload)
				wake, err := chief.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{Instruction: "Review task"})
				card := requireChiefActionGuardCard(t, wake, err, coordinator.CardStatusAutoExecuted)
				assertChiefClosedTaskGateDecision(t, f, card.ID, payload, true)
			})
		}
	})

	t.Run("rejects a result request presented as a plan", func(t *testing.T) {
		f, _, taskID, taskKey := setupChiefGateFixture(t)
		payload := prepareChiefClosedTaskGate(t, f, taskID, taskKey, coordinator.GateActionApproveSubmit)
		payload.Action = coordinator.GateActionApprovePlan
		chief := configureChiefActionGuard(t, f, taskKey, payload)
		wake, err := chief.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{Instruction: "Review plan"})
		card := requireChiefActionGuardCard(t, wake, err, coordinator.CardStatusPending)
		if !strings.Contains(card.DecisionNote, transaction.ErrActionStale.Error()) {
			t.Fatalf("expected stale binding, got %q", card.DecisionNote)
		}
		assertChiefClosedTaskGateDecision(t, f, card.ID, payload, false)
	})

	for _, tc := range []struct {
		name, action, change, note string
	}{
		{
			name: "rejects a stale Desk revision", action: coordinator.GateActionApprovePlan,
			change: "UPDATE desk_meta SET rev = rev + 1", note: transaction.ErrActionStale.Error(),
		},
		{
			name: "rechecks delegation after acquiring locks", action: coordinator.GateActionApproveCritical,
			change: "UPDATE coordinator_settings SET chief_enabled = false WHERE id = 1", note: transaction.ErrActionForbidden.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, taskID, taskKey := setupChiefGateFixture(t)
			payload := prepareChiefClosedTaskGate(t, f, taskID, taskKey, tc.action)
			chief := configureChiefActionGuard(t, f, taskKey, payload)
			wake, err := wakeChiefWithActionGuardChange(t, f, chief, taskID, tc.change)
			card := requireChiefActionGuardCard(t, wake, err, coordinator.CardStatusPending)
			if !strings.Contains(card.DecisionNote, tc.note) {
				t.Fatalf("decision note = %q, want %q", card.DecisionNote, tc.note)
			}
			assertChiefClosedTaskGateDecision(t, f, card.ID, payload, false)
		})
	}
}

func configureChiefActionGuard(
	t *testing.T, f *mergeFixture, taskKey string, payload coordinator.GateDecisionPayload,
) *coordination.ChiefEngine {
	t.Helper()
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA3), AuditSamplePct: intPtr(0),
	})
	svc := f.app.coordination()
	svc.SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(
		t, "Review task", "gate:action-guard", taskKey, "Review task", payload, nil,
	))
	return svc.ChiefEngine()
}

func requireChiefActionGuardCard(
	t *testing.T, wake coordination.CoordinatorChiefWakeResponse, err error, status string,
) coordination.CoordinatorActionCardView {
	t.Helper()
	if err != nil || len(wake.Cards) != 1 || wake.Cards[0].Status != status {
		t.Fatalf("wake: err=%v cards=%+v rejected=%v, want one %q card", err, wake.Cards, wake.RejectedCards, status)
	}
	return wake.Cards[0]
}

func wakeChiefWithActionGuardChange(
	t *testing.T, f *mergeFixture, chief *coordination.ChiefEngine, taskID, change string,
) (coordination.CoordinatorChiefWakeResponse, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := dbgen.New(tx).LockItemRevForUpdate(ctx, taskID); err != nil {
		t.Fatal(err)
	}

	var wake coordination.CoordinatorChiefWakeResponse
	var wakeErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		wake, wakeErr = chief.Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "Review task"})
	}()
	defer func() {
		cancel()
		<-done
	}()

	// Change the committed facts only after Chief reaches the item lock.
	waitForChiefActionGuardLock(t, ctx, tx, f, done)
	if _, err := tx.Exec(ctx, change); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	return wake, wakeErr
}

func waitForChiefActionGuardLock(t *testing.T, ctx context.Context, tx pgx.Tx, f *mergeFixture, done <-chan struct{}) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	pid := int32(tx.Conn().PgConn().PID())
	for {
		var blocked bool
		if err := f.app.db.QueryRow(ctx, `
			SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))
		`, pid).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case <-done:
			t.Fatal("Chief finished before waiting for the item lock")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}
