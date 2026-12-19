package coord

import (
	"encoding/json"
	"testing"

	"vernier/internal/schedule"
)

func TestPrioritiesPreserveProjection(t *testing.T) {
	priorities := map[string]string{"VRN-1": "P0", "VRN-2": "P3"}
	raw := json.RawMessage(`{"rev":42,"other":{"id":9007199254740993},"tasks":[{"number":2,"title":"visible","priority":"P0"},{"number":3,"priority":"P1"}]}`)
	got, err := AnnotatePriorities(raw, priorities)
	if err != nil {
		t.Fatal(err)
	}
	var projection struct {
		Rev   int
		Other struct{ ID int64 }
		Tasks []schedule.Task
	}
	if err := json.Unmarshal(got, &projection); err != nil {
		t.Fatal(err)
	}
	if projection.Rev != 42 || projection.Other.ID != 9007199254740993 || len(projection.Tasks) != 2 {
		t.Fatalf("projection changed: %s", got)
	}
	snap := schedule.Snapshot{Tasks: []schedule.Task{
		{Number: 2, Title: "visible", Priority: "P0"},
		{Number: 3, Priority: "P1"},
	}}
	ApplyPriorities(&snap, priorities)
	if len(snap.Tasks) != 2 || snap.Tasks[0].Priority != "P3" || snap.Tasks[1].Priority != "P1" {
		t.Fatalf("wrong schedule priorities: %+v", snap.Tasks)
	}
	for i, task := range snap.Tasks {
		visible := projection.Tasks[i]
		if task.Number != visible.Number || task.Priority != visible.Priority || task.Title != visible.Title {
			t.Fatalf("different task at %d: %+v vs %+v", i, task, visible)
		}
	}
}

func TestAnnotatePrioritiesUnchangedOrInvalid(t *testing.T) {
	priorities := map[string]string{"VRN-1": "P1"}
	for _, raw := range []string{`{"tasks": null}`, `{ "rev": 42 }`, `{"tasks":[{"number":2}]}`} {
		got, err := AnnotatePriorities(json.RawMessage(raw), priorities)
		if err != nil || string(got) != raw {
			t.Errorf("unchanged state %q: %s, %v", raw, got, err)
		}
	}
	for _, raw := range []string{`{`, `{"tasks":{}}`, `{"tasks":[{"number":1},{"number":"2"}]}`, `{"tasks":[{}]}`} {
		if got, err := AnnotatePriorities(json.RawMessage(raw), priorities); err == nil || got != nil {
			t.Errorf("invalid input %q returned %s, %v", raw, got, err)
		}
	}
}
