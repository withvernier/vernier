package coordination_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func TestChiefClosedTaskGate(t *testing.T) {
	for _, action := range []string{
		coordinator.GateActionApprovePlan, coordinator.GateActionApproveSubmit, coordinator.GateActionApproveCritical,
	} {
		t.Run(action, func(t *testing.T) {
			for _, state := range []string{"open", "closed", "close_wins", "origin_write_fails"} {
				t.Run(state, func(t *testing.T) {
					testChiefClosedTaskGate(t, action, state)
				})
			}
		})
	}
}

func testChiefClosedTaskGate(t *testing.T, action, state string) {
	f, q, taskID, taskKey := setupChiefGateFixture(t)
	ctx := t.Context()
	payload := prepareChiefClosedTaskGate(t, f, taskID, taskKey, action)
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		ControlLevel: strPtr(coordination.ControlLevelA3), AuditSamplePct: intPtr(0),
	})
	svc := f.app.coordination()
	svc.SetCoordinatorChiefExecutor(fakeGateDecisionExecutor(
		t, "Review task", "gate:closed-task", taskKey, "Review task", payload, nil,
	))

	if state == "closed" {
		status := "cancelled"
		if action == coordinator.GateActionApproveCritical {
			status = "superseded"
		}
		postActionRes(t, f, Command{Action: "close_task", Task: taskID, Status: status})
	}
	if state == "origin_write_fails" {
		stmt := "ALTER TABLE decision_origin ADD CONSTRAINT reject_chief_origin CHECK (false) NOT VALID"
		if payload.LetterID > 0 {
			stmt = "ALTER TABLE critical_decision_origin ADD CONSTRAINT reject_chief_origin CHECK (false) NOT VALID"
		}
		mustExec(t, ctx, f.app.db, stmt)
	}

	var wake coordination.CoordinatorChiefWakeResponse
	var err error
	if state == "close_wins" {
		wake, err = wakeChiefDuringTaskClose(t, f, taskID)
	} else {
		wake, err = svc.ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "Review task"})
	}
	if err != nil || len(wake.Cards) != 1 {
		t.Fatalf("wake: err=%v cards=%+v rejected=%v", err, wake.Cards, wake.RejectedCards)
	}
	card := wake.Cards[0]
	row, err := q.CoordinatorCardGetByID(ctx, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus := coordinator.CardStatusExpired
	switch state {
	case "open":
		wantStatus = coordinator.CardStatusAutoExecuted
	case "origin_write_fails":
		wantStatus = coordinator.CardStatusPending
		if !strings.Contains(row.DecisionNote, "reject_chief_origin") {
			t.Fatalf("expected origin write failure in card note, got %q", row.DecisionNote)
		}
	}
	if card.Status != wantStatus || row.Status != wantStatus {
		t.Fatalf("card status in wake=%q, stored=%q, want %q (note %q)", card.Status, row.Status, wantStatus, row.DecisionNote)
	}
	if state != "open" && (row.DecidedBy != "" || row.DecidedAt != nil) {
		t.Fatalf("card has a decision actor or timestamp: %+v", row)
	}
	assertChiefClosedTaskGateDecision(t, f, card.ID, payload, state == "open")
}

func prepareChiefClosedTaskGate(
	t *testing.T, f *mergeFixture, taskID, taskKey, action string,
) coordinator.GateDecisionPayload {
	t.Helper()
	switch action {
	case coordinator.GateActionApprovePlan:
		return chiefSecurityGatePayload(t, f, taskID, taskKey, "A2")
	case coordinator.GateActionApproveCritical:
		return chiefSecurityGatePayload(t, f, taskID, taskKey, "A3")
	default:
		plan := chiefSecurityGatePayload(t, f, taskID, taskKey, "A2")
		postActionRes(t, f, Command{Action: "approve", ID: plan.RequestID, Body: "Approved"})
		reqID, _ := submitGreenPartCoord(t, f, taskID, "feat/chief-close", "main", "docs/guide.md", "# Guide\n")
		return coordinator.GateDecisionPayload{Gate: "A2", Action: action, RequestID: reqID}
	}
}

func wakeChiefDuringTaskClose(t *testing.T, f *mergeFixture, taskID string) (coordination.CoordinatorChiefWakeResponse, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	// Hold the task row while Chief sees the previous committed state. Leave
	// the Desk revision alone so A3 reaches the transactional task check.
	if err := dbgen.New(tx).WorkCloseTask(ctx, dbgen.WorkCloseTaskParams{
		TaskID: taskID, ClosedStatus: "cancelled",
	}); err != nil {
		t.Fatal(err)
	}
	chief := f.app.coordination().ChiefEngine()
	var wake coordination.CoordinatorChiefWakeResponse
	var wakeErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		wake, wakeErr = chief.Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "Review task during close"})
	}()
	defer func() {
		cancel()
		<-done
	}()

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
			break
		}
		select {
		case <-done:
			t.Fatalf("Chief finished before waiting for the task lock: err=%v cards=%+v", wakeErr, wake.Cards)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	return wake, wakeErr
}

func assertChiefClosedTaskGateDecision(t *testing.T, f *mergeFixture, cardID int64, payload coordinator.GateDecisionPayload, accepted bool) {
	t.Helper()
	ctx := t.Context()
	id := payload.RequestID
	stmt := `SELECT actor_id, verdict, COALESCE(origin, '') FROM decision
		LEFT JOIN decision_origin USING (request_id) WHERE request_id = $1`
	if payload.LetterID > 0 {
		id = payload.LetterID
		stmt = `SELECT actor_id, verdict, COALESCE(origin, '') FROM critical_decision
			LEFT JOIN critical_decision_origin USING (letter_id) WHERE letter_id = $1`
	}
	var actor, verdict, origin string
	err := f.app.db.QueryRow(ctx, stmt, id).Scan(&actor, &verdict, &origin)
	if accepted {
		if err != nil || actor != "coordinator:chief" || verdict != "approve" || origin != "delegated_auto" {
			t.Fatalf("decision for %d: actor=%q verdict=%q origin=%q err=%v", id, actor, verdict, origin, err)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected no decision for %d, got actor=%q verdict=%q origin=%q err=%v", id, actor, verdict, origin, err)
	}
	var logged bool
	if err := f.app.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT FROM autonomy_audit_log WHERE card_id = $1 AND action = 'auto_accept')
	`, cardID).Scan(&logged); err != nil || logged != accepted {
		t.Fatalf("card %d auto_accept audit: exists=%v want=%v err=%v", cardID, logged, accepted, err)
	}
}
