package coordination

import (
	"context"
	"fmt"

	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

type dispatchBlockQueries interface {
	CoordinatorHasSkippedForPlan(context.Context, dbgen.CoordinatorHasSkippedForPlanParams) (bool, error)
	CoordinatorCountFailedForPlan(context.Context, dbgen.CoordinatorCountFailedForPlanParams) (int64, error)
}

// Match Dispatcher.PartBlockedForPlan before path selection. SyncCompatible
// still checks the current state at dispatch time. Never use a partial map on
// read failure: it could select a different winner and delete pending work.
func scheduleExclusions(ctx context.Context, q dispatchBlockQueries, snap schedule.Snapshot, cap int) (map[string]string, error) {
	_, _, active, _ := schedule.CollectActiveRuns(snap.Tasks)
	excluded := make(map[string]string)
	for _, task := range snap.Tasks {
		if task.Kind == "group" || task.State != "results_due" || task.Verdict != "approve" {
			continue
		}
		key := task.Key()
		for _, part := range task.Parts {
			if _, busy := active[[2]string{key, part.Key}]; busy || !part.Unfinished() {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			id := key + ":" + part.Key
			skipped, err := q.CoordinatorHasSkippedForPlan(ctx, dbgen.CoordinatorHasSkippedForPlanParams{TaskKey: key, PartKey: part.Key, PlanVersion: task.Plan})
			if err != nil {
				return nil, fmt.Errorf("read skipped dispatch for %s: %w", id, err)
			}
			if skipped {
				excluded[id] = "skipped"
				continue
			}
			failures, err := q.CoordinatorCountFailedForPlan(ctx, dbgen.CoordinatorCountFailedForPlanParams{TaskKey: key, PartKey: part.Key, PlanVersion: task.Plan})
			if err != nil {
				return nil, fmt.Errorf("read dispatch failures for %s: %w", id, err)
			}
			if failures >= int64(cap) {
				excluded[id] = "retry_cap"
			}
		}
	}
	return excluded, nil
}
