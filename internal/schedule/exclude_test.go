package schedule

import (
	"reflect"
	"slices"
	"testing"
)

func TestBuildWithExcludedSelectsOverlappingCandidates(t *testing.T) {
	t.Parallel()
	blocked := exclusionTestTask(1, "pkg/")
	blocked.Priority = "P0"
	blocked.Parts = append(blocked.Parts, PartSpec{Key: "R2", State: "missing", Depends: []string{"R1"}})
	dependent := exclusionTestTask(4, "dependent.go")
	dependent.Parts[0].Depends = []string{"VRN-1:R1"}
	snap := Snapshot{Tasks: []Task{blocked, exclusionTestTask(2, "pkg/a.go"), exclusionTestTask(3, "pkg/b.go"), dependent}}

	baseline := Build(t.Context(), snap, "", Options{})
	if len(baseline.Compatible) != 1 || baseline.Compatible[0].Task != "VRN-1" {
		t.Fatalf("expected the high-priority part to win without exclusions, got %+v", baseline.Compatible)
	}
	for _, excluded := range []map[string]string{nil, {}} {
		if got := BuildWithExcluded(t.Context(), snap, "", Options{}, excluded); !reflect.DeepEqual(got, baseline) {
			t.Fatalf("expected the same report as Build with no exclusions, got %+v", got)
		}
	}

	for _, code := range []string{"retry_cap", "skipped"} {
		t.Run(code, func(t *testing.T) {
			report := BuildWithExcluded(t.Context(), snap, "", Options{}, map[string]string{"VRN-1:R1": code})
			if report.Failure != nil || len(report.Compatible) != 2 || report.Compatible[0].Task != "VRN-2" || report.Compatible[1].Task != "VRN-3" {
				t.Fatalf("expected both overlapping alternatives to be selectable, got %+v", report)
			}
			if len(report.Waiting) != 3 {
				t.Fatalf("expected the excluded part and its two dependents to wait, got %+v", report.Waiting)
			}
			waiting := report.Waiting[0]
			if waiting.Task != "VRN-1" || waiting.Part != "R1" || waiting.Plan != blocked.Plan || waiting.State != "missing" ||
				!slices.Equal(waiting.Paths, []string{"pkg/"}) || len(waiting.Reasons) != 1 || waiting.Reasons[0].Code != code ||
				waiting.Reason == "" || waiting.UnblockHint == "" {
				t.Fatalf("expected an explicit exclusion with an unblock hint, got %+v", waiting)
			}
			assertExcludedDependency(t, report.Waiting[1], "VRN-1", "R2", "R1")
			assertExcludedDependency(t, report.Waiting[2], "VRN-4", "R1", "VRN-1:R1")
		})
	}
}

func TestBuildWithExcludedPreservesActivePathConflicts(t *testing.T) {
	t.Parallel()
	active := exclusionTestTask(1, "pkg/a.go")
	active.Runs = []Run{{ID: 17, Plan: active.Plan, Part: "R1", Holder: "alice"}}
	snap := Snapshot{Tasks: []Task{active, exclusionTestTask(2, "pkg/a.go")}}
	report := BuildWithExcluded(t.Context(), snap, "", Options{}, map[string]string{"VRN-1:R1": "skipped"})
	if report.Failure != nil || len(report.Active) != 1 || report.Active[0].Run != 17 || len(report.Compatible) != 0 || len(report.Waiting) != 1 {
		t.Fatalf("expected the active part to keep its path lock, got %+v", report)
	}
	waiting := report.Waiting[0]
	if waiting.Task != "VRN-2" || len(waiting.Reasons) != 1 || waiting.Reasons[0].Code != "path_conflict" {
		t.Fatalf("expected the overlapping part to report the active path conflict, got %+v", waiting)
	}
}

func assertExcludedDependency(t *testing.T, waiting Waiting, task, part, dep string) {
	t.Helper()
	if waiting.Task != task || waiting.Part != part || len(waiting.Reasons) != 1 {
		t.Fatalf("expected %s %s to wait for %s, got %+v", task, part, dep, waiting)
	}
	reason := waiting.Reasons[0]
	if reason.Code != "dependency" || reason.Status != "missing" || !slices.Equal(reason.Depends, []string{dep}) {
		t.Fatalf("expected %s to retain its original state as a dependency, got %+v", dep, reason)
	}
}

func exclusionTestTask(number int64, path string) Task {
	return Task{
		Number: number, Branch: "main", Repo: "r", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{path}}},
	}
}
