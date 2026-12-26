package coordination

import (
	"context"
	"fmt"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

const scheduleExclusionsBatchLimit int32 = 50000

type dispatchBlockQueries interface {
	CoordinatorHasSkippedForPlan(context.Context, dbgen.CoordinatorHasSkippedForPlanParams) (bool, error)
	CoordinatorCountFailedForPlan(context.Context, dbgen.CoordinatorCountFailedForPlanParams) (int64, error)
}

type dispatchBatchListQueries interface {
	CoordinatorListDispatches(context.Context, int32) ([]dbgen.CoordinatorDispatch, error)
}

type schedulePartCandidate struct {
	id          string
	taskKey     string
	partKey     string
	planVersion int64
}

type dispatchPlanKey struct {
	taskKey     string
	partKey     string
	planVersion int64
}

func collectScheduleExclusionCandidates(snap schedule.Snapshot) []schedulePartCandidate {
	_, _, active, _ := schedule.CollectActiveRuns(snap.Tasks)
	var candidates []schedulePartCandidate
	for _, task := range snap.Tasks {
		if task.Kind == "group" || task.State != "results_due" || task.Verdict != "approve" {
			continue
		}
		key := task.Key()
		for _, part := range task.Parts {
			if _, busy := active[[2]string{key, part.Key}]; busy || !part.Unfinished() {
				continue
			}
			candidates = append(candidates, schedulePartCandidate{
				id:          key + ":" + part.Key,
				taskKey:     key,
				partKey:     part.Key,
				planVersion: task.Plan,
			})
		}
	}
	return candidates
}

func applyBatchScheduleExclusions(
	ctx context.Context,
	batch dispatchBatchListQueries,
	candidates []schedulePartCandidate,
	cap int,
	excluded map[string]string,
) ([]schedulePartCandidate, error) {
	rows, err := batch.CoordinatorListDispatches(ctx, scheduleExclusionsBatchLimit)
	if err != nil {
		return nil, fmt.Errorf("list dispatches for schedule exclusions: %w", err)
	}
	truncated := len(rows) >= int(scheduleExclusionsBatchLimit)
	skipped := make(map[dispatchPlanKey]bool)
	failedCounts := make(map[dispatchPlanKey]int64)
	for _, row := range rows {
		k := dispatchPlanKey{taskKey: row.TaskKey, partKey: row.PartKey, planVersion: row.PlanVersion}
		switch row.Status {
		case coordinator.DispatchSkipped:
			skipped[k] = true
		case coordinator.DispatchFailed:
			failedCounts[k]++
		}
	}
	var remaining []schedulePartCandidate
	for _, cand := range candidates {
		k := dispatchPlanKey{taskKey: cand.taskKey, partKey: cand.partKey, planVersion: cand.planVersion}
		if skipped[k] {
			excluded[cand.id] = "skipped"
			continue
		}
		if truncated {
			remaining = append(remaining, cand)
			continue
		}
		if failedCounts[k] >= int64(cap) {
			excluded[cand.id] = "retry_cap"
		}
	}
	return remaining, nil
}

// Match Dispatcher.PartBlockedForPlan before path selection. SyncCompatible
// still checks the current state at dispatch time. Never use a partial map on
// read failure: it could select a different winner and delete pending work.
func scheduleExclusions(ctx context.Context, q dispatchBlockQueries, snap schedule.Snapshot, cap int) (map[string]string, error) {
	candidates := collectScheduleExclusionCandidates(snap)
	excluded := make(map[string]string)
	if len(candidates) == 0 {
		return excluded, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if batch, ok := q.(dispatchBatchListQueries); ok {
		remaining, err := applyBatchScheduleExclusions(ctx, batch, candidates, cap, excluded)
		if err != nil {
			return nil, err
		}
		candidates = remaining
	}
	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		skipped, err := q.CoordinatorHasSkippedForPlan(ctx, dbgen.CoordinatorHasSkippedForPlanParams{
			TaskKey: cand.taskKey, PartKey: cand.partKey, PlanVersion: cand.planVersion,
		})
		if err != nil {
			return nil, fmt.Errorf("read skipped dispatch for %s: %w", cand.id, err)
		}
		if skipped {
			excluded[cand.id] = "skipped"
			continue
		}
		failures, err := q.CoordinatorCountFailedForPlan(ctx, dbgen.CoordinatorCountFailedForPlanParams{
			TaskKey: cand.taskKey, PartKey: cand.partKey, PlanVersion: cand.planVersion,
		})
		if err != nil {
			return nil, fmt.Errorf("read dispatch failures for %s: %w", cand.id, err)
		}
		if failures >= int64(cap) {
			excluded[cand.id] = "retry_cap"
		}
	}
	return excluded, nil
}
