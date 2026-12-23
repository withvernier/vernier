package coord

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestCollectNeedsPlanParts(t *testing.T) {
	snap, err := schedule.DecodeSnapshot([]byte(`{
		"task_prefix": "APP",
		"tasks": [
			{"number": 1, "kind": "work", "state": "needs_plan", "repo": "repo", "branch": "main", "title": "New task", "priority": "P1", "closed_status": null},
			{"number": 2, "kind": "group", "state": "needs_plan", "repo": "repo"},
			{"number": 3, "kind": "work", "state": "cancelled", "repo": "repo", "closed_status": "cancelled"},
			{"number": 4, "kind": "work", "state": "superseded", "repo": "repo", "closed_status": "superseded"},
			{"number": 5, "kind": "work", "state": "plan_review", "repo": "repo", "request": 42, "plan": 1},
			{"number": 6, "kind": "work", "state": "needs_plan", "repo": "repo", "request": 43, "plan": 2},
			{"number": 7, "kind": "work", "state": "needs_plan", "repo": "other"},
			{"number": 8, "kind": "work", "state": "needs_plan"},
			{"number": 9, "kind": "work", "state": "needs_plan", "repo": " repo ", "plan": 3}
		]
	}`), nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []schedule.Part{
		{Task: "APP-1", Title: "New task", Priority: "P1", Part: coordinator.PlanDispatchPartKey, Repo: "repo", Branch: "main", State: "needs_plan"},
		{Task: "APP-9", Part: coordinator.PlanDispatchPartKey, Plan: 3, Repo: "repo", State: "needs_plan"},
	}
	if got := CollectNeedsPlanParts(snap.Tasks, " repo "); !reflect.DeepEqual(got, want) {
		t.Fatalf("planning parts = %+v, want %+v", got, want)
	}
	if got := CollectNeedsPlanParts(snap.Tasks, " "); len(got) != 0 {
		t.Fatalf("planning parts for empty project = %+v, want none", got)
	}
}

func TestSyncCompatibleSkipsResumeForPlanningDispatch(t *testing.T) {
	db := &dispatchTimeoutDB{t: t, statuses: make(map[int64]string)}
	runtime := &planDispatchTestRuntime{}
	d := Dispatcher{
		Runtime: runtime,
		Supervisor: dispatchTimeoutSupervisor{start: func(_ context.Context, dispatch coordinator.Dispatch) error {
			db.statuses[dispatch.ID] = coordinator.DispatchRunning
			return nil
		}},
	}
	settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 2, DefaultProfile: "codex"}
	parts := []schedule.Part{
		{Task: "first", Part: coordinator.PlanDispatchPartKey, Repo: "repo"},
		{Task: "second", Part: "R1", Repo: "repo"},
	}
	changed, err := d.SyncCompatible(t.Context(), dbgen.New(db), settings, parts, nil, "refresh", 1)
	if err != nil || !changed {
		t.Fatalf("SyncCompatible changed = %v, error = %v", changed, err)
	}
	if !slices.Equal(runtime.resumeParts, []string{"R1"}) {
		t.Fatalf("TryResume called for %v, want R1 only", runtime.resumeParts)
	}
	if db.approvals != 2 || db.statuses[1] != coordinator.DispatchRunning || db.statuses[2] != coordinator.DispatchRunning {
		t.Fatalf("approvals = %d, statuses = %v, want both dispatches started", db.approvals, db.statuses)
	}
}

type planDispatchTestRuntime struct {
	dispatchTimeoutRuntime
	resumeParts []string
}

func (r *planDispatchTestRuntime) TryResume(_ context.Context, _ *dbgen.Queries, part schedule.Part, _ dbgen.CoordinatorSetting, _ coordinator.RunnersConfig, _ func(string) (string, error), _ Supervisor, _ int64, _ *int32) (bool, int32, error) {
	r.resumeParts = append(r.resumeParts, part.Part)
	return false, 0, nil
}
