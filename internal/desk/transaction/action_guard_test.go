package transaction_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/transaction"
	"vernier/internal/openspec"
)

var actionGuardOperator = transaction.ActionPrincipal{
	Principal: deskkit.Principal{Role: deskkit.RoleOperator},
}

func TestActionGuardA2PlanPG17(t *testing.T) {
	f := newProjectFixture(t)
	task, id := makeDecisionGuardPlan(t, f)
	req := transaction.ActionRequest{
		Kind: transaction.ActionPlanReview, Verdict: "approve",
		RequestID: id, Rev: actionGuardRev(t, f),
	}

	unknown := actionGuardCall(t, f, req, transaction.ActionPrincipal{}, transaction.ErrActionForbidden)
	if unknown != (transaction.ExecutionContext{}) {
		t.Fatalf("unknown caller received execution context: %+v", unknown)
	}
	got := actionGuardCall(t, f, req, actionGuardOperator, nil)
	if got.TaskID != task || got.Plan != 1 || got.Part != "" || got.ActorID != "local" ||
		got.DecisionOrigin != "human_direct" || got.RequestID != id {
		t.Fatalf("plan execution context: %+v", got)
	}

	chief := transaction.ActionPrincipal{
		Principal: deskkit.Principal{Role: deskkit.RoleAgent, ActorID: transaction.AutonomyActorCoordinator},
	}
	actionGuardCall(t, f, req, chief, transaction.ErrActionForbidden)
	chief.AuthorizeDelegation = func(context.Context, pgx.Tx, transaction.ActionRequest) (bool, error) {
		return false, nil
	}
	actionGuardCall(t, f, req, chief, transaction.ErrActionForbidden)
	chief.AuthorizeDelegation = func(_ context.Context, tx pgx.Tx, bound transaction.ActionRequest) (bool, error) {
		return tx != nil && bound == got.ActionRequest, nil
	}
	gotChief := actionGuardCall(t, f, req, chief, nil)
	if gotChief.ActorID != transaction.AutonomyActorCoordinator || gotChief.DecisionOrigin != "delegated_auto" {
		t.Fatalf("Chief execution context: %+v", gotChief)
	}

	actor := deskkit.PrincipalFromContext(seedProjectAdminActor(t, f, f.app.project, "guard-reviewer", "Guard Reviewer"))
	admin := transaction.ActionPrincipal{Principal: actor, ProjectID: f.app.project}
	gotAdmin := actionGuardCall(t, f, req, admin, nil)
	if gotAdmin.ActorID != actor.ActorID || gotAdmin.DecisionOrigin != "human_direct" {
		t.Fatalf("admin execution context: %+v", gotAdmin)
	}
	if _, err := f.app.db.Exec(t.Context(), `UPDATE project_member SET role = 'viewer' WHERE actor_id = $1`, actor.ActorID); err != nil {
		t.Fatal(err)
	}
	actionGuardCall(t, f, req, admin, transaction.ErrActionForbidden)

	stale := req
	stale.Rev--
	actionGuardCall(t, f, stale, actionGuardOperator, transaction.ErrActionStale)
	stale = req
	stale.Plan = 2
	actionGuardCall(t, f, stale, actionGuardOperator, transaction.ErrActionStale)
	stale = req
	stale.TaskID, _ = makeDecisionGuardPlan(t, f)
	stale.Rev = actionGuardRev(t, f)
	actionGuardCall(t, f, stale, actionGuardOperator, transaction.ErrActionStale)
	assertNoDecision(t, f.app, id, 0)
	f.post(t, Command{Action: "return", ID: id, Body: "Revise plan"}, http.StatusOK)
	req.Rev = actionGuardRev(t, f)
	actionGuardCall(t, f, req, actionGuardOperator, transaction.ErrActionStale)
}

func TestActionGuardA2ResultPG17(t *testing.T) {
	f := newProjectFixture(t)
	task, plan := makeDecisionGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	var result int64
	for _, part := range []string{"R1", "R3"} {
		result = criticalAccept(t, &f.client, Command{
			Action: "submit", Task: task, Part: part, Body: "Awaiting review",
		}).Request
	}
	req := transaction.ActionRequest{
		Kind: transaction.ActionResultReview, Verdict: "return", RequestID: result,
		TaskID: task, Plan: 1, Part: "R3", Rev: actionGuardRev(t, f),
	}
	got := actionGuardCall(t, f, req, actionGuardOperator, nil)
	if got.ActionRequest != req || got.DecisionOrigin != "human_direct" {
		t.Fatalf("result execution context: %+v", got)
	}
	wrongPart := req
	wrongPart.Part = "R1"
	actionGuardCall(t, f, wrongPart, actionGuardOperator, transaction.ErrActionStale)
	wrongKind := req
	wrongKind.Kind = transaction.ActionPlanReview
	actionGuardCall(t, f, wrongKind, actionGuardOperator, transaction.ErrActionStale)
	assertNoDecision(t, f.app, result, 0)
	f.post(t, Command{Action: "approve", ID: result}, http.StatusOK)
	req.Rev = actionGuardRev(t, f)
	actionGuardCall(t, f, req, actionGuardOperator, transaction.ErrActionStale)
}

func TestActionGuardA3CriticalPG17(t *testing.T) {
	f := newProjectFixture(t)
	task, plan := makeDecisionGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	_, answer := makeDecisionGuardCritical(t, f, task, "R1")
	req := transaction.ActionRequest{
		Kind: transaction.ActionCriticalReview, Verdict: "approve", RequestID: answer.ID,
		Plan: 1, Part: "R1", PageSHA256: answer.PageSHA256, Rev: actionGuardRev(t, f),
	}
	got := actionGuardCall(t, f, req, actionGuardOperator, nil)
	if got.TaskID != task || got.PageSHA256 != answer.PageSHA256 || got.DecisionOrigin != "human_direct" {
		t.Fatalf("critical execution context: %+v", got)
	}
	wrongPage := req
	wrongPage.PageSHA256 = ""
	actionGuardCall(t, f, wrongPage, actionGuardOperator, transaction.ErrActionStale)
	assertNoDecision(t, f.app, 0, answer.ID)
	f.post(t, Command{Action: "close_task", Task: task, Status: "superseded"}, http.StatusOK)
	actionGuardCall(t, f, req, actionGuardOperator, transaction.ErrTaskClosed)
	assertNoDecision(t, f.app, 0, answer.ID)
}

func TestActionGuardConcurrentClosePG17(t *testing.T) {
	f := newProjectFixture(t)
	task, id := makeDecisionGuardPlan(t, f)
	rev := actionGuardRev(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	closer, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closer.Rollback(ctx) }()
	closeReq := transaction.ActionRequest{Kind: transaction.ActionCancelTask, TaskID: task, Rev: rev}
	actionGuardCall(t, f, closeReq, actionGuardOperator, nil)
	if _, err := f.app.transactions().NewWork(ctx, closer).Apply(
		Command{Action: "close_task", Task: task}, &transaction.Result{}, nil,
	); err != nil {
		t.Fatal(err)
	}

	reviewer, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	blocker, waiter := closer.Conn().PgConn().PID(), reviewer.Conn().PgConn().PID()
	result := make(chan error, 1)
	go func() {
		req := transaction.ActionRequest{
			Kind: transaction.ActionPlanReview, Verdict: "approve", RequestID: id, Rev: rev,
		}
		_, err := transaction.AuthorizeAndLockAction(ctx, reviewer, req, actionGuardOperator)
		_ = reviewer.Rollback(ctx)
		result <- err
	}()
	awaitTaskLock(t, ctx, closer, blocker, waiter, result)
	if err := closer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, transaction.ErrTaskClosed) {
			t.Fatalf("review after concurrent close: got %v, want ErrTaskClosed", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertNoDecision(t, f.app, id, 0)
}

func actionGuardCall(t *testing.T, f *projectFixture, req transaction.ActionRequest, principal transaction.ActionPrincipal, want error) transaction.ExecutionContext {
	t.Helper()
	ctx := t.Context()
	tx, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	got, err := transaction.AuthorizeAndLockAction(ctx, tx, req, principal)
	if !errors.Is(err, want) {
		t.Fatalf("%s %s request %d: got %v, want %v", req.Kind, req.Verdict, req.RequestID, err, want)
	}
	return got
}

func actionGuardRev(t *testing.T, f *projectFixture) int64 {
	t.Helper()
	rev, err := dbgen.New(f.app.db).GetDeskRev(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func TestActionGuardBlocksApproveWithChecksDueAndAllowsReturnMergePG17(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Guard checks due"}, http.StatusOK)
	f.post(t, Command{
		Action: "plan", Task: task,
		Rows: []Criteria{{Text: "Код с обязательной проверкой", Paths: []string{"check.txt"}, RequiredChecks: []string{"Сценарий A"}}},
	}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)

	baseHead := f.git("rev-parse", "HEAD")
	f.git("checkout", "-b", "feat/checks-due")
	runID := criticalAccept(t, &f.client, Command{
		Action: "start", Task: task, Part: "R1", Root: repo.Path, Branch: "feat/checks-due", SHA: baseHead, Holder: "agent",
	}).Run
	if err := os.WriteFile(filepath.Join(repo.Path, "check.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "--", "check.txt")
	f.git("commit", "-m", "feat: check")
	sha := f.git("rev-parse", "HEAD")
	treeSHA := f.git("rev-parse", "--verify", sha+"^{tree}")
	f.postCheckOutcome(t, transaction.CheckOutcomeRequest{
		Rev: f.Rev, Run: runID, Plan: 1, Task: task, Part: "R1",
		Repo: repo.Key, Root: repo.Path, Branch: "feat/checks-due", SHA: sha, TreeSHA: treeSHA, Holder: "agent",
		Checks: []transaction.CheckOutcomeItem{{CheckKey: "unit", Passed: true, ExitCode: 0, DurationMS: 5, EvidenceRef: "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
	}, http.StatusOK)
	resReq := criticalAccept(t, &f.client, Command{
		Action: "submit", Task: task, Part: "R1", Run: runID, Repo: repo.Key, Root: repo.Path, Branch: "feat/checks-due", Holder: "agent", SHA: sha, Body: "С проваленной проверкой",
		Evidence: []openspec.ScenarioEvidence{{
			Scenario: "Сценарий A", Test: "t", Status: openspec.EvidenceFailed, SHA: sha, TreeSHA: treeSHA, Report: "FAIL",
		}},
	}).Request

	// Approve on code submission with failing required checks must be rejected (400), while return stays allowed.
	f.post(t, Command{Action: "approve", ID: resReq}, http.StatusBadRequest)
	returnReq := transaction.ActionRequest{
		Kind: transaction.ActionResultReview, Verdict: "return", RequestID: resReq,
		TaskID: task, Plan: 1, Part: "R1", Rev: actionGuardRev(t, f),
	}
	actionGuardCall(t, f, returnReq, actionGuardOperator, nil)

	// Legacy accepted part stuck in checks_due must be returnable via return_merge.
	if _, err := f.app.db.Exec(t.Context(), `INSERT INTO decision (request_id, actor_id, verdict, reason) VALUES ($1, 'local', 'approve', 'legacy')`, resReq); err != nil {
		t.Fatal(err)
	}
	f.read(t)
	if f.Tasks[0].State != "checks_due" {
		t.Fatalf("expected legacy task state checks_due, got %q", f.Tasks[0].State)
	}
	f.post(t, Command{Action: "return_merge", Task: task, Part: "R1", ID: resReq, Body: "Починить обязательную проверку"}, http.StatusOK)
	f.read(t)
	if f.Tasks[0].State != "results_due" {
		t.Fatalf("expected task returned from checks_due to results_due, got %q", f.Tasks[0].State)
	}
}
