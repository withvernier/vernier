package transaction_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/transaction"
)

func TestClosedDecisionGuard(t *testing.T) {
	for _, status := range []string{"cancelled", "superseded"} {
		t.Run(status, func(t *testing.T) { testClosedDecisions(t, status) })
	}
	t.Run("close_wins_race", testCloseCriticalDecisionRace)
	t.Run("decision_origins", testOpenDecisionOrigins)
	t.Run("autopilot_origins", testAutopilotDecisionOrigins)
}

func testClosedDecisions(t *testing.T, status string) {
	f := newProjectFixture(t)
	draft, planReq := makeDecisionGuardPlan(t, f)
	task, approvedPlan := makeDecisionGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: approvedPlan}, http.StatusOK)
	req := criticalAccept(t, &f.client, Command{
		Action: "submit", Task: task, Part: "R3", Body: "Awaiting review",
	}).Request
	ask, answer := makeDecisionGuardCritical(t, f, task, "R1")
	close := Command{Action: "close_task", Status: status}
	if status == "superseded" {
		close.SupersededBy = f.post(t, Command{Action: "create", Title: "Replacement"}, http.StatusOK)
	}
	close.Task = draft
	f.post(t, close, http.StatusOK)
	close.Task = task
	f.post(t, close, http.StatusOK)

	assertClosedWorkCommands(t, f, draft, status, Command{Action: "approve", ID: planReq})
	ask.Part = "R2"
	decisions := []PartDecision{{ID: req, Verdict: "approve"}}
	mismatched := answer
	mismatched.Task = f.post(t, Command{Action: "create", Title: "Open task"}, http.StatusOK)
	returned := answer
	returned.Verdict, returned.Body = "return", "Revise"
	assertClosedWorkCommands(t, f, task, status,
		Command{Action: "approve", ID: req},
		Command{Action: "decide", Task: task, Decisions: decisions},
		Command{Action: "decide", Decisions: decisions},
		ask, answer, returned, mismatched,
		Command{Action: "decide_critical", ID: answer.ID, Answer: "approve"},
	)
	assertNoDecision(t, f.app, planReq, 0)
	assertNoDecision(t, f.app, req, answer.ID)
	var requests int
	if err := f.app.db.QueryRow(t.Context(),
		"SELECT count(*) FROM critical_request WHERE task_id = $1", task,
	).Scan(&requests); err != nil || requests != 1 {
		t.Fatalf("critical requests = %d, want the original request only (error %v)", requests, err)
	}
}

func makeDecisionGuardPlan(t *testing.T, f *projectFixture) (string, int64) {
	t.Helper()
	task := f.post(t, Command{Action: "create", Title: "Decision guard", Repo: "none"}, http.StatusOK)
	result := criticalAccept(t, &f.client, Command{
		Action: "plan", Task: task, Rows: []Criteria{{Text: "One"}, {Text: "Two"}, {Text: "Three"}},
	})
	return task, result.Request
}

func makeDecisionGuardCritical(t *testing.T, f *projectFixture, task, part string) (Command, Command) {
	t.Helper()
	ask := Command{Action: "critical", Task: task, Plan: 1, Part: part, Change: "New format", Body: "Update importer"}
	letter := criticalAccept(t, &f.client, ask).Letter
	view := criticalSnapshot(t, &f.client, task, part, "pending", letter)
	return ask, Command{
		Action: "decide_critical", Task: task, Plan: 1, Part: part, ID: letter,
		Verdict: "approve", ConfirmL3: true, PageSHA256: view.Critical.PageSHA256,
	}
}

func testCloseCriticalDecisionRace(t *testing.T) {
	f := newProjectFixture(t)
	task, req := makeDecisionGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: req}, http.StatusOK)
	_, answer := makeDecisionGuardCritical(t, f, task, "R1")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	first, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(ctx) }()
	second, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	svc := f.app.transactions()
	close := Command{Action: "close_task", Task: task}
	if _, err := svc.NewWork(ctx, first).Apply(close, &transaction.Result{}, nil); err != nil {
		_ = second.Rollback(ctx)
		t.Fatal(err)
	}

	blockerPID, waiterPID := first.Conn().PgConn().PID(), second.Conn().PgConn().PID()
	result := make(chan error, 1)
	go func() {
		_, err := svc.NewWork(ctx, second).Apply(answer, &transaction.Result{}, nil)
		_ = second.Rollback(ctx)
		result <- err
	}()
	awaitTaskLock(t, ctx, first, blockerPID, waiterPID, result)
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "Задача закрыта (cancelled)") {
			t.Fatalf("critical decision after concurrent closure: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertNoDecision(t, f.app, 0, answer.ID)
}

func testOpenDecisionOrigins(t *testing.T) {
	f := newProjectFixture(t)
	task, req := makeDecisionGuardPlan(t, f)
	approve := Command{Action: "approve", ID: req, Rev: f.Rev}
	restore := rejectWorkApplyInsert(t, f.app, "decision_origin")
	_, err := f.app.change(t.Context(), approve)
	requireWorkApplyInsertFailure(t, err)
	assertNoDecision(t, f.app, req, 0)
	restore()
	f.post(t, approve, http.StatusOK)
	assertDecisionOrigin(t, f.app, req, false, "local", "human_direct")

	for _, part := range []string{"R2", "R3"} {
		req := criticalAccept(t, &f.client, Command{
			Action: "submit", Task: task, Part: part, Body: "Ready",
		}).Request
		decide := Command{Action: "decide", Decisions: []PartDecision{{ID: req, Verdict: "approve"}}}
		if part == "R2" {
			decide.Task = task
		}
		f.post(t, decide, http.StatusOK)
		assertDecisionOrigin(t, f.app, req, false, "local", "human_direct")
	}

	_, answer := makeDecisionGuardCritical(t, f, task, "R1")
	// Force the second write to fail and check that the decision rolled back.
	desktest.MustExec(t, t.Context(), f.app.db,
		"ALTER TABLE critical_decision_origin ADD CONSTRAINT test_reject_origin CHECK (false) NOT VALID")
	answer.Rev = f.Rev
	if _, err := f.app.change(t.Context(), answer); err == nil {
		t.Fatal("critical decision succeeded despite failed origin insert")
	}
	assertNoDecision(t, f.app, 0, answer.ID)
	desktest.MustExec(t, t.Context(), f.app.db,
		"ALTER TABLE critical_decision_origin DROP CONSTRAINT test_reject_origin")
	answer.Sender = transaction.AutonomyActorCoordinator
	f.post(t, answer, http.StatusOK)
	assertDecisionOrigin(t, f.app, answer.ID, true, "local", "human_direct")

	otherTask, planReq := makeDecisionGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: planReq}, http.StatusOK)
	_, answer = makeDecisionGuardCritical(t, f, otherTask, "R1")
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{
		Role: deskkit.RoleOperator, ActorID: transaction.AutonomyActorCoordinator, ProjectRole: deskkit.ProjectRoleAdmin,
	})
	execAsActor(t, f, ctx, answer)
	assertDecisionOrigin(t, f.app, answer.ID, true, transaction.AutonomyActorCoordinator, "delegated_auto")
}

func testAutopilotDecisionOrigins(t *testing.T) {
	f := newProjectFixture(t)
	task, req := makeDecisionGuardPlan(t, f)
	q := dbgen.New(f.app.db)
	if err := q.CoordinatorEnsureSettings(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := q.AutonomyInsertDecision(t.Context(), dbgen.AutonomyInsertDecisionParams{
		RequestID: req, ActorID: transaction.AutonomyActorSystem, Verdict: "approve",
	}); err != nil {
		t.Fatal(err)
	}
	assertDecisionOrigin(t, f.app, req, false, transaction.AutonomyActorSystem, "delegated_auto")
	if _, err := q.AutonomyUpdateSettings(t.Context(), dbgen.AutonomyUpdateSettingsParams{
		ControlLevel: coord.ControlLevelA3, AutonomyMode: coord.ControlLevelToLegacyMode(coord.ControlLevelA3),
		AutoStage: coord.AutoStageReview, MaxAutoRisk: coord.AutoRiskAll,
		MergeTargetMode: coord.MergeTargetMain, HedwigPolicy: coord.HedwigPolicyOff,
	}); err != nil {
		t.Fatal(err)
	}
	ask := Command{Action: "critical", Task: task, Plan: 1, Part: "R1", Change: "New format", Body: "Update importer"}
	letter := criticalAccept(t, &f.client, ask).Letter
	assertDecisionOrigin(t, f.app, letter, true, transaction.AutonomyActorSystem, "delegated_auto")

	desktest.MustExec(t, t.Context(), f.app.db,
		"ALTER TABLE critical_decision_origin ADD CONSTRAINT test_reject_origin CHECK (false) NOT VALID")
	ask.Part = "R2"
	letter = criticalAccept(t, &f.client, ask).Letter
	assertNoDecision(t, f.app, 0, letter)
	criticalSnapshot(t, &f.client, task, "R2", "pending", letter)
	var accepted int
	if err := f.app.db.QueryRow(t.Context(), `
		SELECT count(*) FROM autonomy_audit_log
		WHERE task_id = $1 AND part_key = 'R2' AND stage = 'A3' AND action = 'auto_accept'
	`, task).Scan(&accepted); err != nil || accepted != 0 {
		t.Fatalf("failed A3 approval logged %d acceptances (error %v)", accepted, err)
	}
}

func assertDecisionOrigin(t *testing.T, app *App, id int64, critical bool, wantActor, wantOrigin string) {
	t.Helper()
	sql := "SELECT actor_id, origin FROM decision JOIN decision_origin USING (request_id) WHERE request_id = $1"
	if critical {
		sql = "SELECT actor_id, origin FROM critical_decision JOIN critical_decision_origin USING (letter_id) WHERE letter_id = $1"
	}
	var actor, origin string
	if err := app.db.QueryRow(t.Context(), sql, id).Scan(&actor, &origin); err != nil || actor != wantActor || origin != wantOrigin {
		t.Fatalf("decision %d actor/origin = %q/%q, want %q/%q (error %v)", id, actor, origin, wantActor, wantOrigin, err)
	}
}

func assertNoDecision(t *testing.T, app *App, req, letter int64) {
	t.Helper()
	var present int
	err := app.db.QueryRow(t.Context(), `
		SELECT 1 FROM decision WHERE request_id = $1
		UNION ALL SELECT 1 FROM decision_origin WHERE request_id = $1
		UNION ALL SELECT 1 FROM critical_decision WHERE letter_id = $2
		UNION ALL SELECT 1 FROM critical_decision_origin WHERE letter_id = $2
	`, req, letter).Scan(&present)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected no decision or origin for request %d and letter %d, got %v", req, letter, err)
	}
}
