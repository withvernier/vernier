package schedule

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAssessmentCancellationDiscardsPartialSelection(t *testing.T) {
	for _, timedOut := range []bool{false, true} {
		name, code, want := "cancel", "assessment_cancelled", context.Canceled
		if timedOut {
			name, code, want = "deadline", "assessment_timeout", context.DeadlineExceeded
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if timedOut {
				ctx, cancel = context.WithTimeout(t.Context(), 250*time.Millisecond)
				defer cancel()
			}
			snap := assessmentFixture()
			probed := false
			opts := Options{WorkingCopy: func(ctx context.Context, _ Snapshot, task Task) (string, string, error) {
				probed = true
				if task.Number != 2 {
					t.Fatalf("unexpected probe for task %d", task.Number)
				}
				if !timedOut {
					cancel()
				}
				<-ctx.Done()
				return "", "", ctx.Err()
			}}
			report := Build(ctx, snap, "bob", opts)
			if !probed || report.Failure == nil || !errors.Is(report.Failure, want) ||
				report.Failure.Code != code || len(report.Compatible) != 0 || len(report.Active) != 1 ||
				report.Active[0].Run != 17 || len(report.Waiting) != 2 || len(report.BusyHolders) != 1 {
				t.Fatalf("unexpected interrupted assessment: %+v", report)
			}
			for _, waiting := range report.Waiting {
				if len(waiting.Reasons) != 1 || waiting.Reasons[0].Code != code {
					t.Fatalf("missing assessment reason: %+v", waiting)
				}
			}
			admission, err := Assess(ctx, snap, "bob", opts)
			if !errors.Is(err, want) || len(admission.Eligible) != 0 || len(admission.Active) != 1 {
				t.Fatalf("recovery admission differed: %+v, %v", admission, err)
			}
		})
	}
}

func assessmentFixture() Snapshot {
	task := func(number int64, path string) Task {
		return Task{
			Number: number, Branch: "main", Repo: "r", State: "results_due", Verdict: "approve",
			Plan: 1, Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{path}}},
		}
	}
	ready, overlap, active, review := task(1, "ready.go"), task(2, "overlap.go"), task(3, "active.go"), task(4, "overlap.go")
	active.Runs = []Run{{ID: 17, Plan: 1, Part: "R1", Holder: "alice"}}
	review.Parts[0].State = "review"
	review.Parts[0].Due = []string{"r"}
	review.Parts[0].Commits = map[string]string{"r": "old"}
	return Snapshot{Tasks: []Task{ready, overlap, active, review}}
}
