package transaction_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/transaction"
)

func TestActionGuardLive(t *testing.T) {
	t.Run("single_plan", testLivePlanDecision)
	t.Run("same_task_batch", func(t *testing.T) { testLiveDecisionBatch(t, true) })
	t.Run("cross_task_batch", func(t *testing.T) { testLiveDecisionBatch(t, false) })
	t.Run("critical", testLiveCriticalDecision)
	t.Run("concurrent_critical_replay", testLiveCriticalReplay)
}

func testLivePlanDecision(t *testing.T) {
	f := newProjectFixture(t)
	_, request := makeDecisionGuardPlan(t, f)
	project, err := dbgen.New(f.app.db).GetProjectIdentity(t.Context(), f.app.project)
	if err != nil {
		t.Fatal(err)
	}
	ctx := seedProjectAdminActor(t, f, project.ProjectID, "live-plan-reviewer", "Plan Reviewer")
	p := deskkit.PrincipalFromContext(ctx)
	p.ID = "user:" + p.ActorID
	ctx = deskkit.WithPrincipal(ctx, p)
	// A role under the legacy key cannot replace the persisted project's role.
	seedProjectAdminActor(t, f, f.app.project, p.ActorID, "Plan Reviewer")
	cmd := Command{Action: "return", ID: request, Body: "Revise plan", Rev: f.Rev}
	setLiveReviewerRole(t, f, ctx, project.ProjectID, deskkit.ProjectRoleViewer)
	_, err = f.app.change(ctx, cmd)
	if !errors.Is(err, transaction.ErrActionForbidden) {
		t.Fatalf("plan after revocation: %v", err)
	}
	assertNoDecision(t, f.app, request, 0)
	if rev := actionGuardRev(t, f); rev != cmd.Rev {
		t.Fatalf("denied plan changed revision to %d", rev)
	}
	setLiveReviewerRole(t, f, ctx, project.ProjectID, deskkit.ProjectRoleAdmin)
	execAsActor(t, f, ctx, cmd)
	assertDecisionOrigin(t, f.app, request, false, "live-plan-reviewer", "human_direct")
}

func testLiveDecisionBatch(t *testing.T, sameTask bool) {
	f := newProjectFixture(t)
	task, plan := makeDecisionGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	first := criticalAccept(t, &f.client, Command{Action: "submit", Task: task, Part: "R1", Body: "Ready"}).Request

	other := task
	if !sameTask {
		other, plan = makeDecisionGuardPlan(t, f)
		f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	}
	admin := seedProjectAdminActor(t, f, f.app.project, "live-batch-reviewer", "Batch Reviewer")
	assigned := seedProjectAdminActor(t, f, f.app.project, "assigned-reviewer", "Assigned Reviewer")
	part := "R2"
	second, err := dbgen.New(f.app.db).WorkInsertResultReviewRequest(t.Context(), dbgen.WorkInsertResultReviewRequestParams{
		TaskID: other, Part: &part, PlanRev: 1, ArtifactRef: "result", Commits: []byte("{}"),
		Reviewer: "assigned-reviewer", RequestedBy: "local",
	})
	if err != nil {
		t.Fatal(err)
	}

	decisions := []PartDecision{{ID: first, Task: task, Verdict: "approve"},
		{ID: second, Task: other, Verdict: "return", Reason: "Revise result"}}
	rev := f.Rev
	submit := func(ctx context.Context) error {
		svc := f.app.transactions()
		if !sameTask {
			_, err := svc.ExecuteDecideBatch(ctx, transaction.DecideBatchRequest{Rev: rev, Decisions: decisions})
			return err
		}
		_, err := f.app.change(ctx, Command{Rev: rev, Action: "decide", Task: task, Decisions: decisions})
		return err
	}

	// If any write starts before the second item is authorized, this
	// constraint fails before the gateway returns the permission error.
	desktest.MustExec(t, t.Context(), f.app.db,
		"ALTER TABLE decision_origin ADD CONSTRAINT test_reject_batch_origin CHECK (false) NOT VALID")
	if err := submit(admin); !errors.Is(err, transaction.ErrActionForbidden) {
		t.Fatalf("batch with an unassigned item: %v", err)
	}
	assertNoDecision(t, f.app, first, 0)
	assertNoDecision(t, f.app, second, 0)
	if got := actionGuardRev(t, f); got != rev {
		t.Fatalf("denied batch changed revision to %d", got)
	}
	desktest.MustExec(t, t.Context(), f.app.db,
		"ALTER TABLE decision_origin DROP CONSTRAINT test_reject_batch_origin")
	if err := submit(assigned); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{first, second} {
		assertDecisionOrigin(t, f.app, id, false, "assigned-reviewer", "human_direct")
	}
	if err := submit(assigned); !errors.Is(err, deskkit.Stale) {
		t.Fatalf("replayed batch: %v", err)
	}
}

func testLiveCriticalDecision(t *testing.T) {
	f := newProjectFixture(t)
	task, plan := makeDecisionGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	_, cmd := makeDecisionGuardCritical(t, f, task, "R1")
	cmd.Rev = f.Rev
	admin := seedProjectAdminActor(t, f, f.app.project, "live-critical-reviewer", "Critical Reviewer")
	setLiveReviewerRole(t, f, admin, f.app.project, deskkit.ProjectRoleViewer)
	if _, err := f.app.change(admin, cmd); !errors.Is(err, transaction.ErrActionForbidden) {
		t.Fatalf("critical after revocation: %v", err)
	}
	assertNoDecision(t, f.app, 0, cmd.ID)
	setLiveReviewerRole(t, f, admin, f.app.project, deskkit.ProjectRoleAdmin)

	stale := cmd
	stale.PageSHA256 = cmd.PageSHA256 + "a"
	if _, err := f.app.change(admin, stale); !errors.Is(err, transaction.ErrActionStale) {
		t.Fatalf("critical with stale page: %v", err)
	}
	assertNoDecision(t, f.app, 0, cmd.ID)
	cmd.Sender = transaction.AutonomyActorCoordinator
	execAsActor(t, f, admin, cmd)
	assertDecisionOrigin(t, f.app, cmd.ID, true, "live-critical-reviewer", "human_direct")
}

func testLiveCriticalReplay(t *testing.T) {
	f := newProjectFixture(t)
	task, plan := makeDecisionGuardPlan(t, f)
	f.post(t, Command{Action: "approve", ID: plan}, http.StatusOK)
	_, cmd := makeDecisionGuardCritical(t, f, task, "R1")
	cmd.Rev = f.Rev
	ctx, cancel := context.WithTimeout(deskkit.WithPrincipal(t.Context(), actionGuardOperator.Principal), 10*time.Second)
	defer cancel()
	svc := f.app.transactions()
	first, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(ctx) }()
	if _, err := svc.NewWork(ctx, first).Apply(cmd, &transaction.Result{}, nil); err != nil {
		t.Fatal(err)
	}
	second, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	blocker, waiter := first.Conn().PgConn().PID(), second.Conn().PgConn().PID()
	result := make(chan error, 1)
	go func() {
		_, err := svc.NewWork(ctx, second).Apply(cmd, &transaction.Result{}, nil)
		_ = second.Rollback(ctx)
		result <- err
	}()
	awaitTaskLock(t, ctx, first, blocker, waiter, result)
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, transaction.ErrActionStale) {
			t.Fatalf("critical replay: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertDecisionOrigin(t, f.app, cmd.ID, true, "local", "human_direct")
}

func setLiveReviewerRole(t *testing.T, f *projectFixture, reviewer context.Context, project, role string) {
	t.Helper()
	actor := deskkit.PrincipalFromContext(reviewer).ActorID
	if _, err := dbgen.New(f.app.db).IdentityUpsertProjectMember(t.Context(), dbgen.IdentityUpsertProjectMemberParams{
		ProjectID: project, ActorID: actor, Role: role,
	}); err != nil {
		t.Fatal(err)
	}
}
