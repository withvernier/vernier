package coordination

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

type filterQueries struct {
	skip   bool
	fail   string
	skips  []dbgen.CoordinatorHasSkippedForPlanParams
	counts []dbgen.CoordinatorCountFailedForPlanParams
}

func (q *filterQueries) CoordinatorHasSkippedForPlan(_ context.Context, p dbgen.CoordinatorHasSkippedForPlanParams) (bool, error) {
	q.skips = append(q.skips, p)
	if q.fail == "skip" && p.TaskKey == "TEAM-2" {
		return false, context.DeadlineExceeded
	}
	return q.skip && p.TaskKey == "TEAM-1" && p.PlanVersion == 3, nil
}

func (q *filterQueries) CoordinatorCountFailedForPlan(_ context.Context, p dbgen.CoordinatorCountFailedForPlanParams) (int64, error) {
	q.counts = append(q.counts, p)
	if q.fail == "count" && p.TaskKey == "TEAM-2" {
		return 0, context.DeadlineExceeded
	}
	if p.TaskKey == "TEAM-1" && p.PlanVersion == 3 {
		return 2, nil
	}
	return 1, nil
}

func filterSnapshot() schedule.Snapshot {
	var s schedule.Snapshot
	for i := int64(1); i <= 2; i++ {
		s.Tasks = append(s.Tasks, schedule.Task{TaskPrefix: "TEAM", Number: i, Branch: "main", Repo: "repo", State: "results_due", Verdict: "approve", Plan: 3, Parts: []schedule.PartSpec{{Key: "R1", State: "missing", Paths: []string{"shared.go"}}}})
	}
	s.Tasks[0].Priority = "P0"
	return s
}

func TestScheduleFilterSelectsAlternative(t *testing.T) {
	for _, code := range []string{"skipped", "retry_cap"} {
		t.Run(code, func(t *testing.T) {
			q := &filterQueries{skip: code == "skipped"}
			s := filterSnapshot()
			ex, err := scheduleExclusions(t.Context(), q, s, 2)
			if err != nil || !reflect.DeepEqual(ex, map[string]string{"TEAM-1:R1": code}) {
				t.Fatalf("excluded=%v err=%v", ex, err)
			}
			if q.skip && len(q.counts) != 1 {
				t.Fatal("skipped should take precedence")
			}
			before := schedule.Build(t.Context(), s, "", schedule.Options{})
			after := schedule.BuildWithExcluded(t.Context(), s, "", schedule.Options{}, ex)
			if len(before.Compatible) != 1 || before.Compatible[0].Task != "TEAM-1" || len(after.Compatible) != 1 || after.Compatible[0].Task != "TEAM-2" || len(after.Waiting) != 1 || after.Waiting[0].Reasons[0].Code != code {
				t.Fatalf("before=%+v after=%+v", before, after)
			}
			s.Tasks[0].Plan++
			if ex, err := scheduleExclusions(t.Context(), q, s, 2); err != nil || len(ex) != 0 {
				t.Fatalf("old plan leaked: %v %v", ex, err)
			}
		})
	}
}

func TestScheduleFilterRespectsActiveAndFinished(t *testing.T) {
	q := &filterQueries{skip: true}
	s := filterSnapshot()
	s.Tasks[0].Runs = []schedule.Run{{Part: "R1", Plan: 3, ID: 5, Holder: "busy"}}
	s.Tasks[1].Parts = append(s.Tasks[1].Parts, schedule.PartSpec{Key: "R2", State: "accepted"})
	s.Tasks = append(s.Tasks, schedule.Task{Number: 3, State: "needs_plan", Parts: s.Tasks[1].Parts})
	ex, err := scheduleExclusions(t.Context(), q, s, 2)
	if err != nil || len(ex) != 0 || len(q.skips) != 1 || q.skips[0].TaskKey != "TEAM-2" || q.skips[0].PartKey != "R1" {
		t.Fatalf("excluded=%v reads=%v err=%v", ex, q.skips, err)
	}
	report := schedule.BuildWithExcluded(t.Context(), s, "", schedule.Options{}, ex)
	if len(report.Compatible) != 0 || len(report.Active) != 1 {
		t.Fatalf("lost active ownership: %+v", report)
	}
}

func TestScheduleFilterRejectsPartialResults(t *testing.T) {
	for _, fail := range []string{"skip", "count"} {
		ex, err := scheduleExclusions(t.Context(), &filterQueries{fail: fail}, filterSnapshot(), 2)
		if !errors.Is(err, context.DeadlineExceeded) || ex != nil {
			t.Fatalf("partial map: %v %v", ex, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	q := &filterQueries{}
	if _, err := scheduleExclusions(ctx, q, filterSnapshot(), 2); !errors.Is(err, context.Canceled) || len(q.skips) > 0 {
		t.Fatal("ignored cancellation")
	}
}
