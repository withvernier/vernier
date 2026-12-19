package coord

import (
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestPendingDispatchStackAndPaths(t *testing.T) {
	d := Dispatcher{IsUUID: func(id string) bool { return id == "task" }, Report: func(_ string, err error, _ ...error) {
		if err != nil {
			t.Fatal(err)
		}
	}}
	part := schedule.Part{Task: "VRN-1", Part: "R2", Plan: 3, Paths: []string{"a.go"}, StackBase: &schedule.StackBase{Part: "R1", Branch: "stack", SHA: "base"}}
	task := schedule.Task{ID: "task", Branch: "main"}
	row := d.buildPendingDispatchParams(task, part, "runner", "refresh", 5)
	if row.TaskID == nil || *row.TaskID != "task" || row.BaseRef != "stack" || row.StackBaseSha != "base" || row.PlanVersion != 3 || string(row.Paths) != "[\"a.go\"]" {
		t.Fatalf("pending row = %+v", row)
	}
	part.StackBase.Branch = ""
	if got := d.buildPendingDispatchParams(task, part, "runner", "refresh", 5); got.BaseRef != "base" {
		t.Fatalf("stack SHA fallback = %q", got.BaseRef)
	}
}

func TestDispatchProjectionMalformedPaths(t *testing.T) {
	var reported bool
	got := MapDispatchRow(dbgen.CoordinatorDispatch{ID: 5, Paths: []byte("{")}, func(_ string, err error, _ ...error) { reported = err != nil })
	if !reported || got.ID != 5 || got.Paths == nil || len(got.Paths) != 0 {
		t.Fatalf("dispatch = %+v, reported = %v", got, reported)
	}
}
