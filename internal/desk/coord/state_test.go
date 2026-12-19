package coord

import (
	"testing"
	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestStateDigestIgnoresOrderAndDetectsChanges(t *testing.T) {
	settings := dbgen.CoordinatorSetting{Mode: "auto", WaveUsed: 1}
	dispatches := []dbgen.CoordinatorDispatch{{ID: 1, TaskKey: "VRN-1", PartKey: "R1"}, {ID: 2, TaskKey: "VRN-2", PartKey: "R1"}}
	a := CanonicalStateDigest(settings, dispatches, schedule.Report{}, []string{"b", "a"})
	b := CanonicalStateDigest(settings, []dbgen.CoordinatorDispatch{dispatches[1], dispatches[0]}, schedule.Report{}, []string{"a", "b", "a"})
	if a != b {
		t.Fatal("state digest changed on reorder")
	}
	settings.PausedByBreaker = true
	if CanonicalStateDigest(settings, dispatches, schedule.Report{}, []string{"a", "b"}) == a {
		t.Fatal("breaker change was ignored")
	}
}

func TestBuildChiefActiveRunsDeduplicates(t *testing.T) {
	ds := []dbgen.CoordinatorDispatch{{ID: 7, TaskKey: "VRN-1", PartKey: "R1", Status: coordinator.DispatchPendingConfirm}, {ID: 8, TaskKey: "VRN-2", PartKey: "R1", WorkRunID: 99, Status: "running"}}
	ids, runs := BuildChiefActiveRuns(ds, []schedule.Active{{Task: "VRN-2", Part: "R1", Run: 99}, {Task: "VRN-3", Part: "R1", Run: 100}})
	if ids["VRN-1:R1"] != 7 || len(runs) != 2 || runs[0].WorkRunID != 99 || runs[1].WorkRunID != 100 {
		t.Fatalf("unexpected runs %+v ids %+v", runs, ids)
	}
}
