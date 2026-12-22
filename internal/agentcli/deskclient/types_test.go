package deskclient

import (
	"encoding/json"
	"testing"
)

func TestStateUnmarshalPropagatesTaskPrefixAndLookup(t *testing.T) {
	raw := []byte(`{
		"task_prefix": "app",
		"data": {
			"rev": 7,
			"tasks": [
				{"id": "t-101", "number": 101},
				{"id": "t-102", "number": 102, "task_prefix": "ops"}
			]
		}
	}`)

	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("json.Unmarshal(State): %v", err)
	}
	if s.TaskPrefix != "APP" {
		t.Fatalf("s.TaskPrefix = %q, want %q", s.TaskPrefix, "APP")
	}
	if len(s.Data.Tasks) != 2 {
		t.Fatalf("len(s.Data.Tasks) = %d, want 2", len(s.Data.Tasks))
	}
	if got := s.Data.Tasks[0].Key(); got != "APP-101" {
		t.Fatalf("tasks[0].Key() = %q, want %q", got, "APP-101")
	}
	if got := s.Data.Tasks[1].Key(); got != "OPS-102" {
		t.Fatalf("tasks[1].Key() = %q, want %q", got, "OPS-102")
	}

	found, err := s.Lookup("APP-101")
	if err != nil {
		t.Fatalf("Lookup(APP-101): %v", err)
	}
	if found.ID != "t-101" || found.Key() != "APP-101" {
		t.Fatalf("Lookup(APP-101) = %+v, want t-101/APP-101", found)
	}

	foundLower, err := s.Lookup(" app-101 ")
	if err != nil {
		t.Fatalf("Lookup( app-101 ): %v", err)
	}
	if foundLower.ID != "t-101" {
		t.Fatalf("Lookup( app-101 ).ID = %q, want t-101", foundLower.ID)
	}

	foundExplicit, err := s.Lookup("OPS-102")
	if err != nil {
		t.Fatalf("Lookup(OPS-102): %v", err)
	}
	if foundExplicit.ID != "t-102" || foundExplicit.Key() != "OPS-102" {
		t.Fatalf("Lookup(OPS-102) = %+v, want t-102/OPS-102", foundExplicit)
	}

	if _, err := s.Lookup("VRN-101"); err == nil {
		t.Fatalf("Lookup(VRN-101) unexpectedly succeeded for APP state")
	}
}

func TestTaskKeyAndStateDefaultsToVRN(t *testing.T) {
	if got := (Task{Number: 101}).Key(); got != "VRN-101" {
		t.Fatalf("Task{Number: 101}.Key() = %q, want VRN-101", got)
	}
	if got := (Task{Number: 101, TaskPrefix: "bad-prefix"}).Key(); got != "VRN-101" {
		t.Fatalf("invalid prefix Key() = %q, want VRN-101", got)
	}

	var s State
	if err := json.Unmarshal([]byte(`{"data":{"rev":1,"tasks":[{"number":101}]}}`), &s); err != nil {
		t.Fatalf("json.Unmarshal(default): %v", err)
	}
	if s.TaskPrefix != "VRN" {
		t.Fatalf("default s.TaskPrefix = %q, want VRN", s.TaskPrefix)
	}
	if got := s.Data.Tasks[0].Key(); got != "VRN-101" {
		t.Fatalf("default tasks[0].Key() = %q, want VRN-101", got)
	}
}

func TestStateFilterCriticalLinksAndLookupWithoutUnmarshal(t *testing.T) {
	var s State
	s.TaskPrefix = "APP"
	s.Data.Tasks = []Task{
		{ID: "t-101", Number: 101},
		{ID: "t-102", Number: 102, TaskPrefix: "custom"},
	}

	found, err := s.Lookup("APP-101")
	if err != nil {
		t.Fatalf("Lookup(APP-101) before FilterCriticalLinks: %v", err)
	}
	if found.Key() != "APP-101" {
		t.Fatalf("found.Key() = %q, want APP-101", found.Key())
	}

	s.FilterCriticalLinks()
	if got := s.Data.Tasks[0].Key(); got != "APP-101" {
		t.Fatalf("after FilterCriticalLinks tasks[0].Key() = %q, want APP-101", got)
	}
	if got := s.Data.Tasks[1].Key(); got != "CUSTOM-102" {
		t.Fatalf("after FilterCriticalLinks tasks[1].Key() = %q, want CUSTOM-102", got)
	}
}
