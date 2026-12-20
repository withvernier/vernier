package coord

import (
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestPendingDispatchStackAndPaths(t *testing.T) {
	d := Dispatcher{}
	const validUUID = "11111111-1111-1111-1111-111111111111"
	part := schedule.Part{Task: "VRN-1", Part: "R2", Plan: 3, Paths: []string{"a.go"}, StackBase: &schedule.StackBase{Part: "R1", Branch: "stack", SHA: "base"}}
	task := schedule.Task{ID: validUUID, Branch: "main"}
	row := d.buildPendingDispatchParams(task, part, "runner", "refresh", 5)
	if row.TaskID == nil || *row.TaskID != validUUID || row.BaseRef != "stack" || row.StackBaseSha != "base" || row.PlanVersion != 3 || string(row.Paths) != "[\"a.go\"]" {
		t.Fatalf("pending row = %+v", row)
	}
	part.StackBase.Branch = ""
	if got := d.buildPendingDispatchParams(task, part, "runner", "refresh", 5); got.BaseRef != "base" {
		t.Fatalf("stack SHA fallback = %q", got.BaseRef)
	}
	if got := d.buildPendingDispatchParams(schedule.Task{ID: "not-a-uuid", Branch: "main"}, part, "runner", "refresh", 5); got.TaskID != nil {
		t.Fatalf("unexpected non-UUID task id = %q", *got.TaskID)
	}
}

func TestDispatchProjectionMalformedPaths(t *testing.T) {
	var reported bool
	got := MapDispatchRow(dbgen.CoordinatorDispatch{ID: 5, Paths: []byte("{")}, func(_ string, err error, _ ...error) { reported = err != nil })
	if !reported || got.ID != 5 || got.Paths == nil || len(got.Paths) != 0 {
		t.Fatalf("dispatch = %+v, reported = %v", got, reported)
	}
}
