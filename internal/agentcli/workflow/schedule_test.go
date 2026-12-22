package workflow

import (
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func TestBuildScheduleCustomTaskPrefixSatisfiesAcceptedDependency(t *testing.T) {
	var s deskclient.State
	s.TaskPrefix = "APP"
	s.Data.Rev = 1
	s.Data.Tasks = []deskclient.Task{
		{
			ID:      "t-101",
			Number:  101,
			Title:   "Base task",
			State:   "results_due",
			Verdict: "approve",
			Plan:    1,
			Parts: []deskclient.Part{
				{Key: "R1", State: "accepted", Paths: []string{"pkg/a.go"}},
				{Key: "R2", State: "missing", Paths: []string{"pkg/b.go"}},
			},
		},
		{
			ID:      "t-102",
			Number:  102,
			Title:   "Dependent task",
			State:   "results_due",
			Verdict: "approve",
			Plan:    1,
			Parts: []deskclient.Part{
				{
					Key:     "R1",
					State:   "missing",
					Paths:   []string{"pkg/c.go"},
					Depends: []string{"APP-101:R1"},
				},
			},
		},
	}

	snap := ToScheduleSnapshot(s)
	if snap.TaskPrefix != "APP" {
		t.Fatalf("snap.TaskPrefix = %q, want APP", snap.TaskPrefix)
	}
	if len(snap.Tasks) != 2 || snap.Tasks[0].Key() != "APP-101" || snap.Tasks[1].Key() != "APP-102" {
		t.Fatalf("unexpected snapshot task keys: %+v", snap.Tasks)
	}

	report := BuildSchedule(s, "")
	if len(report.Waiting) != 0 {
		t.Fatalf("expected no waiting parts, got %+v", report.Waiting)
	}
	if len(report.Compatible) != 2 {
		t.Fatalf("len(report.Compatible) = %d, want 2: %+v", len(report.Compatible), report.Compatible)
	}

	ready := make(map[string]bool, len(report.Compatible))
	for _, part := range report.Compatible {
		ready[part.Task+":"+part.Part] = true
	}
	if !ready["APP-101:R2"] || !ready["APP-102:R1"] {
		t.Fatalf("ready parts = %+v, want APP-101:R2 and APP-102:R1", report.Compatible)
	}
}

func TestToScheduleTaskPreservesExplicitTaskPrefix(t *testing.T) {
	st := ToScheduleTask(deskclient.Task{Number: 42, TaskPrefix: "APP"})
	if st.TaskPrefix != "APP" {
		t.Fatalf("st.TaskPrefix = %q, want APP", st.TaskPrefix)
	}
	if got := st.Key(); got != "APP-42" {
		t.Fatalf("st.Key() = %q, want APP-42", got)
	}
}
