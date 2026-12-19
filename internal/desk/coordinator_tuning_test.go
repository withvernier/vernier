package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestCoordinatorChiefReadsSavedCoalescerWindowAtStart(t *testing.T) {
	f := newChiefFixture(t)
	for _, wait := range []time.Duration{500 * time.Millisecond, 10 * time.Second} {
		f.app.StopCoordinatorChief()
		q := dbgen.New(f.app.db)
		if _, err := q.CoordinatorChiefUpdateSettings(t.Context(), dbgen.CoordinatorChiefUpdateSettingsParams{
			CoalesceWindowMs: int32(wait.Milliseconds()), MaxTurnsPerSession: 20, InterventionBudgetPct: 15,
		}); err != nil {
			t.Fatal(err)
		}
		e := f.app.chiefEngine()
		e.start()
		// Use a future event timestamp so the background timer cannot flush it.
		at := time.Now().Add(time.Hour)
		e.coalescer.Push(coordinator.CoalescerEvent{Kind: "decision", ReceivedAt: at})
		deadline, exists := e.coalescer.NextDeadline()
		if !exists || !deadline.Equal(at.Add(wait)) {
			t.Fatalf("for a saved %s, deadline=%v exists=%t", wait, deadline, exists)
		}
	}
}

func TestCoordinatorConfiguredPriorityReachesStateAndSchedule(t *testing.T) {
	f := newCoordinatorFixture(t)
	firstID := f.createApprovedTask(t, "P0 · legacy", []string{"pkg/a.go"})
	secondID := f.createApprovedTask(t, "P3 · explicit", []string{"pkg/a.go"})
	c := f.app.coordinatorEngine()
	initial, err := c.loadScheduleSnapshot(t.Context())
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
	c.loadConfigsFromDisk()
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
	_, report, err := c.buildScheduleSnapshot(t.Context())
	if err != nil || len(report.Compatible) != 1 || report.Compatible[0].Task != second {
		t.Fatalf("configured priority did not govern scheduling: %+v (%v)", report, err)
	}
	if report.Compatible[0].PriorityTier() != 0 {
		t.Fatalf("schedule did not project explicit priority: %+v", report.Compatible[0])
	}
}

func TestCoordinatorPriorityProjectionAvoidsUnlistedTasks(t *testing.T) {
	c := &deskCoordinator{coordCfg: coordinator.CoordinatorConfig{TaskPriorities: map[string]string{
		"VRN-1": "P0", "VRN-2": "P3",
	}}}
	raw, err := c.annotateTaskPriorities(json.RawMessage(`{"rev":1,"tasks":[{"number":2,"title":"visible"}]}`))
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
	c, q := f.app.coordinatorEngine(), dbgen.New(f.app.db)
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
	if blocked, err := c.isPartRetryCapReached(ctx, q, task, "R1", 1); blocked || err != nil {
		t.Fatalf("default cap blocked after one failure: %t (%v)", blocked, err)
	}
	path := filepath.Join(f.cfgDir, coordinator.CoordinatorConfigFilename)
	if err := os.WriteFile(path, []byte("part_retry_cap: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.loadConfigsFromDisk()
	if blocked, err := c.isPartRetryCapReached(ctx, q, task, "R1", 1); !blocked || err != nil {
		t.Fatalf("configured cap did not block after one failure: %t (%v)", blocked, err)
	}
	if blocked, err := c.isPartRetryCapReached(ctx, q, task, "R1", 2); blocked || err != nil {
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
	return (&App{}).longRunningWriteDeadlineMiddleware(next)
}

func TestCoordinatorOperationResponseTimeoutFollowsExecutionBudget(t *testing.T) {
	app := &App{}
	t.Cleanup(app.StopCoordinator)
	chief, deep, intake := "7m", "8m", "9m"
	app.coordinatorEngine().coordCfg.ExecutionLimits = coordinator.ExecutionLimits{
		ChiefTimeout: &chief, ChiefDeepAnalysisTimeout: &deep, IntakeTimeout: &intake,
	}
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
		if got := app.operationResponseTimeout(tc.path); got != tc.want {
			t.Errorf("response deadline for %s = %s, want %s", tc.path, got, tc.want)
		}
	}
}
