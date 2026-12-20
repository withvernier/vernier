package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/schedule"
)

func TestCoordinatorChiefReadsSavedCoalescerWindowAtStart(t *testing.T) {
	f := newChiefFixture(t)
	for _, wait := range []time.Duration{500 * time.Millisecond, 10 * time.Second} {
		f.app.coordination().StopCoordinatorChief()
		q := dbgen.New(f.app.db)
		if _, err := q.CoordinatorChiefUpdateSettings(t.Context(), dbgen.CoordinatorChiefUpdateSettingsParams{
			CoalesceWindowMs: int32(wait.Milliseconds()), MaxTurnsPerSession: 20, InterventionBudgetPct: 15,
		}); err != nil {
			t.Fatal(err)
		}
		e := f.app.coordination().ChiefEngine()
		e.Start()
		// Use a future event timestamp so the background timer cannot flush it.
		at := time.Now().Add(time.Hour)
		e.Coalescer().Push(coordinator.CoalescerEvent{Kind: "decision", ReceivedAt: at})
		deadline, exists := e.Coalescer().NextDeadline()
		if !exists || !deadline.Equal(at.Add(wait)) {
			t.Fatalf("for a saved %s, deadline=%v exists=%t", wait, deadline, exists)
		}
	}
}

func TestCoordinatorConfiguredPriorityReachesStateAndSchedule(t *testing.T) {
	f := newCoordinatorFixture(t)
	firstID := f.createApprovedTask(t, "P0 · legacy", []string{"pkg/a.go"})
	secondID := f.createApprovedTask(t, "P3 · explicit", []string{"pkg/a.go"})
	c := f.app.coordination().CoordinatorEngine()
	initial, err := c.LoadScheduleSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var first, second string
	for _, task := range initial.Tasks {
		switch task.ID {
		case firstID:
			first = task.Key()
		case secondID:
			second = task.Key()
		}
	}
	if first == "" || second == "" {
		t.Fatalf("test tasks missing from snapshot: %s %s", firstID, secondID)
	}
	path := filepath.Join(f.cfgDir, coordinator.CoordinatorConfigFilename)
	content := fmt.Sprintf("projects:\n  %q:\n    task_priorities:\n      %s: P3\n      %s: P0\n", f.app.project, first, second)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c.LoadConfigsFromDisk()
	var state StateSnapshot
	f.mustOperatorJSON(t, http.MethodGet, "/api/state", nil, &state)
	snap, err := schedule.DecodeSnapshot(state.Data, nil)
	if err != nil {
		t.Fatal(err)
	}
	priorities := map[string]string{}
	for _, task := range snap.Tasks {
		priorities[task.Key()] = task.Priority
	}
	if priorities[first] != "P3" || priorities[second] != "P0" {
		t.Fatalf("state priorities missing: %v", priorities)
	}
	_, report, err := c.BuildScheduleSnapshot(t.Context())
	if err != nil || len(report.Compatible) != 1 || report.Compatible[0].Task != second {
		t.Fatalf("configured priority did not govern scheduling: %+v (%v)", report, err)
	}
	if report.Compatible[0].PriorityTier() != 0 {
		t.Fatalf("schedule did not project explicit priority: %+v", report.Compatible[0])
	}
}

func TestCoordinatorPriorityProjectionAvoidsUnlistedTasks(t *testing.T) {
	c := &coordination.Engine{}
	c.SetConfig(coordinator.CoordinatorConfig{TaskPriorities: map[string]string{
		"VRN-1": "P0", "VRN-2": "P3",
	}})
	raw, err := c.AnnotateTaskPriorities(json.RawMessage(`{"rev":1,"tasks":[{"number":2,"title":"visible"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := schedule.DecodeSnapshot(raw, nil)
	if err != nil || len(snap.Tasks) != 1 || snap.Tasks[0].Key() != "VRN-2" || snap.Tasks[0].Priority != "P3" {
		t.Fatalf("unexpected priority projection: %s (%v)", raw, err)
	}
}

func TestCoordinatorConfiguredRetryCapCountsFailuresPerPlan(t *testing.T) {
	f := newCoordinatorFixture(t)
	c, q := f.app.coordination().CoordinatorEngine(), dbgen.New(f.app.db)
	ctx := t.Context()
	task := f.createApprovedTask(t, "retry cap", []string{"pkg/a.go"})
	dispatch, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
		TaskKey: task, PartKey: "R1", PlanVersion: 1, Repo: f.app.project, Paths: []byte("[]"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{ID: dispatch.ID, Status: coordinator.DispatchFailed}); err != nil {
		t.Fatal(err)
	}
	if blocked, err := c.Dispatcher().PartRetryCapReached(ctx, q, task, "R1", 1); blocked || err != nil {
		t.Fatalf("default cap blocked after one failure: %t (%v)", blocked, err)
	}
	path := filepath.Join(f.cfgDir, coordinator.CoordinatorConfigFilename)
	if err := os.WriteFile(path, []byte("part_retry_cap: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.LoadConfigsFromDisk()
	if blocked, err := c.Dispatcher().PartRetryCapReached(ctx, q, task, "R1", 1); !blocked || err != nil {
		t.Fatalf("configured cap did not block after one failure: %t (%v)", blocked, err)
	}
	if blocked, err := c.Dispatcher().PartRetryCapReached(ctx, q, task, "R1", 2); blocked || err != nil {
		t.Fatalf("failed earlier plan affected the new plan: %t (%v)", blocked, err)
	}
}

func TestCoordinatorRecoveryBudgetsFollowConfiguredTimeouts(t *testing.T) {
	deep, intake := "7m", "60s"
	cfg := coordinator.CoordinatorConfig{ExecutionLimits: coordinator.ExecutionLimits{
		ChiefDeepAnalysisTimeout: &deep, IntakeTimeout: &intake,
	}}
	if got := coord.ChiefRecoveryBudget(cfg); got != 14*time.Minute+15*time.Second {
		t.Fatalf("Chief recovery budget=%s, want time for two deep attempts", got)
	}
	if got := coord.IntakeJobBudget(cfg.IntakeExecutionTimeout()); got != 150*time.Second {
		t.Fatalf("queued intake budget=%s, want 150s", got)
	}
	if got := coord.IntakeJobBudget(coordinator.DefaultIntakeTimeout); got != 2*time.Minute {
		t.Fatalf("default queued intake budget=%s, want 2m", got)
	}
}

func longRunningWriteDeadlineMiddleware(next http.Handler) http.Handler {
	return writeDeadlineMiddleware(&App{}, next)
}

func TestCoordinatorOperationResponseTimeoutFollowsExecutionBudget(t *testing.T) {
	app := &App{}
	t.Cleanup(app.coordination().StopCoordinator)
	chief, deep, intake := "7m", "8m", "9m"
	app.coordination().CoordinatorEngine().SetConfig(coordinator.CoordinatorConfig{ExecutionLimits: coordinator.ExecutionLimits{
		ChiefTimeout: &chief, ChiefDeepAnalysisTimeout: &deep, IntakeTimeout: &intake,
	}})
	for _, tc := range []struct {
		path string
		want time.Duration
	}{
		{"/p/example/api/coordinator/chief/wake", 16*time.Minute + 15*time.Second},
		{"/api/coordinator/journal/digest", 7*time.Minute + 15*time.Second},
		{"/api/coordinator/intake/enqueue", 18*time.Minute + 45*time.Second},
		{"/api/git/merge", 6 * time.Minute},
		{"/p/example/api/git/merge-batch", 6 * time.Minute},
	} {
		if !isLongRunningWriteRoute(http.MethodPost, tc.path) {
			t.Errorf("response deadline is not applied on %s", tc.path)
		}
		if got := operationResponseTimeout(app, tc.path); got != tc.want {
			t.Errorf("response deadline for %s = %s, want %s", tc.path, got, tc.want)
		}
	}
}

func TestCoordinatorScheduleTimeoutKeepsPendingAndRejectsCardSnapshot(t *testing.T) {
	f := newCoordinatorFixture(t)
	f.createApprovedTask(t, "Ready task", []string{"pkg/a.go"})
	c := f.app.coordination().CoordinatorEngine()
	ctx := t.Context()
	before, err := c.Refresh(ctx, "test_baseline", 0)
	if err != nil || before.ReadyCount != 1 || len(before.Dispatches) != 1 {
		t.Fatalf("expected one pending dispatch, got %+v: %v", before, err)
	}
	id := before.Dispatches[0].ID
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shim := fmt.Sprintf(`#!/bin/sh
case "$*" in
  *"rev-parse --verify refs/heads/main^{commit}"*) exec /bin/sleep 30 ;;
esac
exec "%s" "$@"
`, git)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(shim), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err = c.Refresh(ctx, "test_timeout", 0)
	assertScheduleTimeout(t, err)
	q := dbgen.New(f.app.db)
	row, err := q.CoordinatorGetDispatchByID(ctx, id)
	if err != nil || row.Status != coordinator.DispatchPendingConfirm || f.sup.startedCount() != 0 {
		t.Fatalf("refresh altered the pending dispatch: %+v, err=%v, starts=%d", row, err, f.sup.startedCount())
	}
	chief := f.app.coordination().ChiefEngine()
	_, err = chief.ListCards(ctx, "", "", "", 10)
	assertScheduleTimeout(t, err)
}

func assertScheduleTimeout(t *testing.T, err error) {
	t.Helper()
	var failure *schedule.AssessmentFailure
	if !errors.As(err, &failure) || !errors.Is(err, context.DeadlineExceeded) || failure.Code != "assessment_timeout" {
		t.Fatalf("expected scheduling timeout, got %v", err)
	}
}

func TestCoordinatorServicesConcurrentLookupAndIndependentRestart(t *testing.T) {
	type engines struct {
		coordinator *coordination.Engine
		chief       *coordination.ChiefEngine
		intake      *coordination.IntakeEngine
	}
	lookup := func(app *App) engines {
		return engines{app.coordination().CoordinatorEngine(), app.coordination().ChiefEngine(), app.coordination().IntakeEngine()}
	}
	app, other := &App{}, &App{}
	for _, a := range []*App{app, other} {
		t.Cleanup(a.coordination().StopCoordinator)
		t.Cleanup(a.coordination().StopCoordinatorIntake)
		t.Cleanup(a.coordination().StopCoordinatorChief)
	}
	const workers = 32
	ready := make(chan struct{})
	got := make(chan engines, workers)
	for range workers {
		go func() { <-ready; got <- lookup(app) }()
	}
	close(ready)
	first := <-got
	for range workers - 1 {
		if next := <-got; next != first {
			t.Fatal("concurrent lookups returned different coordinator engines")
		}
	}
	second := lookup(other)
	if first.coordinator == second.coordinator || first.chief == second.chief || first.intake == second.intake {
		t.Fatal("two applications share a coordinator engine")
	}
	app.coordination().StopCoordinatorChief()
	app.coordination().StopCoordinatorChief()
	restarted := lookup(app)
	if restarted.chief == first.chief || restarted.coordinator != first.coordinator || restarted.intake != first.intake {
		t.Fatal("stopping chief must replace only the chief engine")
	}
	app.coordination().StopCoordinatorIntake()
	app.coordination().StopCoordinator()
	last := lookup(app)
	if last.intake == first.intake || last.coordinator == first.coordinator || last.chief != restarted.chief {
		t.Fatal("coordinator and intake should restart independently of chief")
	}
	if lookup(other) != second {
		t.Fatal("stopping one application changed the other")
	}
}

func TestCoordinatorServicesStopDuringStartup(t *testing.T) {
	f := newChiefFixture(t)
	app := f.app
	app.coordination().StopCoordinatorChief()
	app.coordination().StopCoordinatorIntake()
	app.coordination().StopCoordinator()
	app.coordination().SetCoordinatorConfigDir(f.cfgDir)
	app.coordination().SetCoordinatorSupervisor(f.sup)
	c, chief, intake := app.coordination().CoordinatorEngine(), app.coordination().ChiefEngine(), app.coordination().IntakeEngine()
	for _, tc := range []struct {
		name        string
		start, stop func()
	}{
		{"coordinator", c.Start, app.coordination().StopCoordinator},
		{"chief", chief.Start, app.coordination().StopCoordinatorChief},
		{"intake", intake.Start, app.coordination().StopCoordinatorIntake},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := make(chan struct{})
			var wg sync.WaitGroup
			for _, op := range []func(){tc.start, tc.start, tc.stop, tc.stop} {
				wg.Go(func() { <-gate; op() })
			}
			close(gate)
			wg.Wait()
			// A handler may still have the old pointer after Stop detached it.
			tc.start()
		})
	}
	if c == app.coordination().CoordinatorEngine() || chief == app.coordination().ChiefEngine() || intake == app.coordination().IntakeEngine() {
		t.Fatal("detached engine was reused")
	}
	app.coordination().SetCoordinatorConfigDir(f.cfgDir)
	app.coordination().SetCoordinatorSupervisor(f.sup)
	app.coordination().CoordinatorEngine().Start()
	app.coordination().ChiefEngine().Start()
	app.coordination().IntakeEngine().Start()
	if _, err := app.coordination().RefreshCoordinator(t.Context(), "manual", 0); err != nil {
		t.Fatalf("refresh after restart: %v", err)
	}
}
