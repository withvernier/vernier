package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
)

func TestCoordinatorSupervisorLaunchRollbackAndRetry(t *testing.T) {
	for _, resume := range []bool{false, true} {
		t.Run(fmt.Sprintf("resume=%t", resume), func(t *testing.T) {
			testCoordinatorSupervisorLaunchRollback(t, resume)
		})
	}
}

func testCoordinatorSupervisorLaunchRollback(t *testing.T, resume bool) {
	t.Helper()
	ctx := t.Context()
	f, sup, _ := newSupervisorFixture(t)
	allowTestBinaries(f, "sh")
	taskID := f.createApprovedTask(t, "Coordinator launch rollback", []string{"pkg/a.go"})
	taskKey := lookupRecoveryTaskKey(t, ctx, f.app, taskID)
	d, _ := prepareDispatchPlanBinding(t, f, sup, taskID, taskKey, 1, resume)
	wt, branch, head := d.WorktreePath, d.Branch, ""
	if resume {
		var err error
		head, err = f.app.repos[f.app.project].WorktreeHead(ctx, wt, branch)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		wt, branch, head = mustCreateTestWorktree(t, f.app, taskKey)
	}
	dirtyFile := filepath.Join(wt, "pkg", "a.go")
	content := "package pkg\n// uncommitted resume work\n"
	if resume {
		if err := os.MkdirAll(filepath.Dir(dirtyFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dirtyFile, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	profile := coordinator.RunnerProfile{
		Binary: "sh", Args: []string{"-c", "exec sleep 30"}, PromptMode: coordinator.PromptModeStdin, Parser: coordinator.ParserText,
	}
	launch, err := sup.PrepareDispatchLaunch(ctx, d, profile)
	if err != nil {
		t.Fatal(err)
	}
	launch.SetWorktree(wt, branch, head, resume)
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	var canceledRun int64
	err = sup.RegisterAndLaunchDispatch(attempt, launch, nil, func(workRunID int64, _ string) (string, error) {
		canceledRun = workRunID
		cancel()
		return "", attempt.Err()
	})
	if !errors.Is(err, context.Canceled) || canceledRun == 0 || sup.HasActiveDispatch(d.ID) {
		t.Fatalf("cancelled launch returned %v, run=%d, process active=%t", err, canceledRun, sup.HasActiveDispatch(d.ID))
	}
	var ended bool
	if err := f.app.db.QueryRow(ctx, "SELECT ended_at IS NOT NULL FROM work_run WHERE id = $1", canceledRun).Scan(&ended); err != nil || !ended {
		t.Fatalf("aborted work run must end, ended=%t, err=%v", ended, err)
	}

	if resume {
		got, err := os.ReadFile(dirtyFile)
		if err != nil || string(got) != content {
			t.Fatalf("saved worktree changed during rollback: %q, err=%v", got, err)
		}
	} else {
		if _, err := os.Stat(wt); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fresh worktree survived rollback: %v", err)
		}
		wt, branch, head = mustCreateTestWorktree(t, f.app, taskKey)
		launch.SetWorktree(wt, branch, head, resume)
	}
	if err := sup.RegisterAndLaunchDispatch(ctx, launch, nil, func(id int64, _ string) (string, error) {
		if id == canceledRun {
			t.Fatal("retry reused the abandoned work run")
		}
		return "continue", nil
	}); err != nil {
		t.Fatalf("same dispatch could not be launched after rollback: %v", err)
	}
	if !sup.HasActiveDispatch(d.ID) {
		t.Fatal("retry did not publish an active process")
	}
	if err := sup.StopDispatch(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
}

func TestCoordinatorIsolationLaunch(t *testing.T) {
	// Registering the HTTP handler starts background runner discovery, which
	// uses the same lookup hook as prepareDispatchLaunch.
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, "")
	cfgDir := t.TempDir()
	app.coordination().SetCoordinatorConfigDir(cfgDir)
	s := app.coordination().AttachCoordinatorSupervisor()
	if err := os.WriteFile(filepath.Join(cfgDir, "isolation.yaml"), []byte(fmt.Sprintf("projects:\n  %q:\n    sandbox: {image: test, cpus: 1, memory_mib: 128, network: none, workspace: ro}\n", app.project)), 0600); err != nil {
		t.Fatal(err)
	}
	app.coordination().SetCoordinatorLookPath(func(name string) (string, error) {
		if name != "docker" {
			t.Errorf("host runner used: %s", name)
			return "", os.ErrNotExist
		}
		return "/test/docker", nil
	})
	d := coordination.CoordinatorDispatch{ProfileID: "sandbox", TaskID: "11111111-1111-4111-8111-111111111111", Repo: app.project}
	launch, err := s.PrepareDispatchLaunch(t.Context(), d, coordinator.RunnerProfile{Binary: "test-agent"})
	if err != nil || !launch.Isolated() || launch.BinaryPath() != "/test/docker" {
		t.Fatalf("isolation not applied: %v", err)
	}
	d.ProfileID = "fallback"
	app.coordination().SetCoordinatorLookPath(func(name string) (string, error) {
		t.Errorf("missing isolation policy must block lookup of %s", name)
		return "", os.ErrNotExist
	})
	if _, err := s.PrepareDispatchLaunch(t.Context(), d, coordinator.RunnerProfile{Binary: "test-agent"}); err == nil {
		t.Fatal("missing policy allowed")
	}
}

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
	f, sup, _ := newSupervisorFixture(t, coordination.WithSupervisorBreaker(1, 0))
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

	f.app.coordination().SetCoordinatorLookPath(func(binary string) (string, error) {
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
		if !errors.Is(err, stale) || runs != previousRuns || runPlan != previousRuns || sup.IsBreakerOpen() {
			t.Fatalf("changed plan: err=%v runs=%d breaker_open=%t", err, runs, sup.IsBreakerOpen())
		}
		return
	}
	if err != nil || runs != previousRuns+1 || runPlan != int(version) {
		t.Fatalf("current plan: err=%v runs=%d stored_plan=%d", err, runs, runPlan)
	}
}

func prepareDispatchPlanBinding(t *testing.T, f *coordTestFixture, sup *DeskCoordinatorSupervisor, taskID, taskKey string, version int64, resume bool) (coordination.CoordinatorDispatch, coordination.CoordinatorDispatch) {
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
		return coordination.MapDispatchRow(row), coordination.CoordinatorDispatch{}
	}

	wt, branch, head := mustCreateTestWorktree(t, f.app, taskKey)
	first, err := sup.StartWorkRun(ctx, q, coordination.MapDispatchRow(row), taskID, holder, wt, branch, head)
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
	return coordination.MapDispatchRow(next), coordination.MapDispatchRow(prev)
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

func TestCoordinatorResumeClaimConcurrentCancellationAndRetry(t *testing.T) {
	f, _, _ := newSupervisorFixture(t)
	ctx := t.Context()
	taskID := f.createApprovedTask(t, "Interrupted worker", []string{"pkg/a.go"})
	taskKey := lookupRecoveryTaskKey(t, ctx, f.app, taskID)
	q := dbgen.New(f.app.db)
	previous := seedInterruptedDispatch(t, ctx, q, taskID, taskKey, "Interrupted worker", 0,
		t.TempDir(), "coord/interrupted", "session-before-restart", false, 0)
	coord := f.app.coordination().CoordinatorEngine()
	rev := f.currentRev(t)
	crash := crashdb.New(f.app.db)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if row, claimed, err := coord.ClaimAndInsertAutoResume(cancelled, previous, "agy", rev); !errors.Is(err, context.Canceled) || claimed || row.ID != 0 {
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
			row, claimed, err := coord.ClaimAndInsertAutoResume(ctx, previous, "agy", rev)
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
	if row, claimed, err := coord.ClaimAndInsertAutoResume(ctx, previous, "agy", rev); err != nil || claimed || row.ID != 0 {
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
	coord := f.app.coordination().CoordinatorEngine()
	rev := f.currentRev(t)
	f.createApprovedTask(t, "Another decision changed the snapshot", []string{"pkg/b.go"})

	if row, claimed, err := coord.ClaimAndInsertAutoResume(ctx, previous, "agy", rev); !errors.Is(err, stale) || claimed || row.ID != 0 {
		t.Fatalf("outdated snapshot returned row=%d claimed=%t err=%v", row.ID, claimed, err)
	}
	outdated := previous
	outdated.PlanVersion++
	if row, claimed, err := coord.ClaimAndInsertAutoResume(ctx, outdated, "agy", f.currentRev(t)); !errors.Is(err, stale) || claimed || row.ID != 0 {
		t.Fatalf("outdated plan returned row=%d claimed=%t err=%v", row.ID, claimed, err)
	}
	if got, err := crashdb.New(f.app.db).CrashGetDispatchResumedBy(ctx, previous.ID); err != nil || got != nil {
		t.Fatalf("outdated admission changed predecessor: resumed by %v, err=%v", got, err)
	}
}

func TestSupervisorBuildPromptAndResumePromptEnrichedEndToEnd(t *testing.T) {
	f, sup, _ := newSupervisorFixture(t)
	repoDir := f.app.repos[f.app.project].Path
	archYAML := strings.TrimSpace(`
system: {id: vernier, name: Vernier}
containers:
  - {id: server, name: Сервер}
components:
  - id: desk
    name: HTTP и обработка команд
    container: server
    code: [pkg]
  - id: model
    name: Данные
    container: server
    code: [sql]
relations:
  - {from: desk, to: model, label: Читает состояние}
`) + "\n"
	archPath := filepath.Join(repoDir, "openspec", "architecture.yaml")
	if err := os.MkdirAll(filepath.Dir(archPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archPath, []byte(archYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	taskID := createEnrichApprovedTask(t, f, "Enriched prompt task", []Criteria{{
		Text:           "Реальный критерий части R1 для Turn-1 промпта",
		Paths:          []string{"pkg/a.go", "pkg/new_part.go"},
		RequiredChecks: []string{"Реальная проверка R1 проходит без плейсхолдеров"},
	}})
	taskKey := "VRN-1"

	q := dbgen.New(f.app.db)
	d := coordination.CoordinatorDispatch{
		TaskID:      taskID,
		TaskKey:     taskKey,
		TaskTitle:   "Enriched prompt task",
		PartKey:     "R1",
		PlanVersion: 1,
		Paths:       []string{"pkg/a.go", "pkg/new_part.go"},
	}

	prompt, err := sup.BuildPrompt(t.Context(), q, d, taskID, 99, "codex-r1", repoDir, "coord/r1", "main")
	if err != nil {
		t.Fatalf("buildPrompt: %v", err)
	}
	for _, want := range []string{
		"Part criterion:",
		"Реальный критерий части R1 для Turn-1 промпта",
		"| File | Lines | Budget (600/120) |",
		"| pkg/a.go | 1 | 599 remaining (of 600) |",
		"| pkg/new_part.go | new | 600 remaining (of 600) |",
		"desk (server) — HTTP и обработка команд",
		"Allowed outgoing: desk -> model",
		"go test -race ./pkg && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		`EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'Реальная проверка R1 проходит без плейсхолдеров' -cmd 'go test -race ./pkg' | jq -c '[.scenario_evidence]')`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("buildPrompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{"<PKG>", "<REQUIRED_CHECK>", "<REV>"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("buildPrompt must not contain %q:\n%s", forbidden, prompt)
		}
	}

	resumePrompt, err := sup.BuildResumePrompt(t.Context(), q, d, d, taskID, 100, "codex-r1", repoDir, "coord/r1", "main", " M pkg/a.go", "finish", true)
	if err != nil {
		t.Fatalf("buildResumePrompt: %v", err)
	}
	for _, want := range []string{
		"Resume Task:",
		"| pkg/a.go | 1 | 599 remaining (of 600) |",
		"go test -race ./pkg && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base main && vrn agent test-guard -worktree",
		`EV=$(vrn agent evaluate -ref HEAD -timeout 5m -scenario 'Реальная проверка R1 проходит без плейсхолдеров' -cmd 'go test -race ./pkg' | jq -c '[.scenario_evidence]')`,
	} {
		if !strings.Contains(resumePrompt, want) {
			t.Fatalf("buildResumePrompt missing %q:\n%s", want, resumePrompt)
		}
	}
	for _, forbidden := range []string{"<PKG>", "<REQUIRED_CHECK>", "<REV>"} {
		if strings.Contains(resumePrompt, forbidden) {
			t.Fatalf("buildResumePrompt must not contain %q:\n%s", forbidden, resumePrompt)
		}
	}
}

func createEnrichApprovedTask(t *testing.T, f *coordTestFixture, title string, rows []Criteria) string {
	t.Helper()
	rec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "create", Title: title, Body: "task body", Repo: f.app.project, Rev: f.currentRev(t),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("create task = %d %s", rec.Code, rec.Body.String())
	}
	var created transaction.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	planRec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "plan", Task: created.Task, Rows: rows, Rev: f.currentRev(t),
	})
	if planRec.Code != http.StatusOK {
		t.Fatalf("plan task = %d %s", planRec.Code, planRec.Body.String())
	}
	var planned transaction.Result
	if err := json.Unmarshal(planRec.Body.Bytes(), &planned); err != nil {
		t.Fatal(err)
	}
	appRec := f.doOperator(t, http.MethodPost, "/api/action", Command{
		Action: "approve", ID: planned.Request, Rev: f.currentRev(t),
	})
	if appRec.Code != http.StatusOK {
		t.Fatalf("approve plan = %d %s", appRec.Code, appRec.Body.String())
	}
	return created.Task
}
