package desk

import (
	"errors"
	"fmt"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

func TestCoordinatorSupervisorBindsDispatchPlanAtStart(t *testing.T) {
	for _, resume := range []bool{false, true} {
		for _, changePlan := range []bool{false, true} {
			t.Run(fmt.Sprintf("resume=%t/changed=%t", resume, changePlan), func(t *testing.T) {
				testCoordinatorSupervisorPlanBinding(t, resume, changePlan)
			})
		}
	}
}

func testCoordinatorSupervisorPlanBinding(t *testing.T, resume, changePlan bool) {
	t.Helper()
	ctx := t.Context()
	f, sup, _ := newSupervisorFixture(t, WithSupervisorBreaker(1, 0))
	taskID := f.createApprovedTask(t, "Plan binding", []string{"pkg/a.go"})
	taskKey := lookupRecoveryTaskKey(t, ctx, f.app, taskID)
	var previousRuns int
	version := int64(1)
	if !changePlan {
		approveNextDispatchPlan(t, f, taskID)
		version = 2
	}
	d, prev := prepareDispatchPlanBinding(t, f, sup, taskID, taskKey, version, resume)
	if resume {
		previousRuns = 1
	}
	profile := coordinator.RunnerProfile{
		Label: "Test shell", Binary: "sh", Args: []string{"-c", "exec sleep 30"}, PromptMode: coordinator.PromptModeStdin,
		Parser: coordinator.ParserText,
	}

	f.app.SetCoordinatorLookPath(func(binary string) (string, error) {
		if binary != "sh" {
			return "", fmt.Errorf("unexpected binary %q", binary)
		}
		if changePlan {
			approveNextDispatchPlan(t, f, taskID)
		}
		return "/bin/sh", nil
	})
	var err error
	if resume {
		err = sup.ResumeDispatch(ctx, d, prev, profile, "")
	} else {
		err = sup.StartDispatch(ctx, d, profile)
	}
	var runs, runPlan int
	if readErr := f.app.db.QueryRow(ctx, `
SELECT count(*)::integer, coalesce(max(plan_rev), 0)::integer FROM work_run WHERE task_id = $1
`, taskID).Scan(&runs, &runPlan); readErr != nil {
		t.Fatal(readErr)
	}
	if changePlan {
		if !errors.Is(err, stale) || runs != previousRuns || runPlan != previousRuns || sup.breaker.IsOpen() {
			t.Fatalf("changed plan: err=%v runs=%d breaker_open=%t", err, runs, sup.breaker.IsOpen())
		}
		return
	}
	if err != nil || runs != previousRuns+1 || runPlan != int(version) {
		t.Fatalf("current plan: err=%v runs=%d stored_plan=%d", err, runs, runPlan)
	}
}

func prepareDispatchPlanBinding(t *testing.T, f *coordTestFixture, sup *DeskCoordinatorSupervisor, taskID, taskKey string, version int64, resume bool) (CoordinatorDispatch, CoordinatorDispatch) {
	t.Helper()
	ctx := t.Context()
	q := dbgen.New(f.app.db)
	const holder = "plan-binding"
	paths := []byte(`["pkg/a.go"]`)
	if version == 2 {
		paths = []byte(`["pkg/b.go"]`)
	}
	row, err := q.CoordinatorUpsertPendingDispatch(ctx, dbgen.CoordinatorUpsertPendingDispatchParams{
		TaskID: &taskID, TaskKey: taskKey, TaskTitle: "Plan binding", PartKey: "R1", PlanVersion: version,
		Repo: f.app.project, ProfileID: "test-sh", BaseRef: "main", Paths: paths,
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err = q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{
		ID: row.ID, ProfileID: "test-sh", Holder: holder,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resume {
		return mapDispatchRow(row), CoordinatorDispatch{}
	}

	wt, branch, head := mustCreateTestWorktree(t, f.app, taskKey)
	first, err := sup.startWorkRun(ctx, q, mapDispatchRow(row), taskID, holder, wt, branch, head)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.change(ctx, Command{Action: "stop", Task: taskID, Run: first, Holder: holder, Rev: f.currentRev(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
		ID: row.ID, WorkRunID: first, Branch: branch, WorktreePath: wt,
	}); err != nil {
		t.Fatal(err)
	}
	prev, err := q.CoordinatorMarkDispatchInterruptedByRestart(ctx, dbgen.CoordinatorMarkDispatchInterruptedByRestartParams{ID: row.ID})
	if err != nil {
		t.Fatal(err)
	}
	next, err := q.CoordinatorInsertQueuedResume(ctx, dbgen.CoordinatorInsertQueuedResumeParams{
		TaskID: &taskID, TaskKey: taskKey, TaskTitle: row.TaskTitle, PartKey: row.PartKey, PlanVersion: prev.PlanVersion,
		Repo: row.Repo, ProfileID: row.ProfileID, Holder: holder, BaseRef: row.BaseRef,
		Branch: branch, WorktreePath: wt, TriggerEvent: "resume", Paths: prev.Paths,
	})
	if err != nil {
		t.Fatal(err)
	}
	return mapDispatchRow(next), mapDispatchRow(prev)
}

func approveNextDispatchPlan(t *testing.T, f *coordTestFixture, taskID string) {
	t.Helper()
	ctx := t.Context()
	planned, err := f.app.change(ctx, Command{
		Action: "plan", Task: taskID, Rev: f.currentRev(t),
		Rows: []Criteria{{Text: "New plan for the same part", Paths: []string{"pkg/b.go"}}},
	})
	if err != nil {
		t.Fatalf("create next plan: %v", err)
	}
	if _, err := f.app.change(ctx, Command{Action: "approve", ID: planned.Request, Rev: f.currentRev(t)}); err != nil {
		t.Fatalf("approve next plan: %v", err)
	}
	cand, err := dbgen.New(f.app.db).RunGetStartCandidate(ctx, dbgen.RunGetStartCandidateParams{TaskID: taskID, Part: "R1"})
	if err != nil || cand.PlanRev != 2 {
		t.Fatalf("expected approved version 2 before start, got %d: %v", cand.PlanRev, err)
	}
}
