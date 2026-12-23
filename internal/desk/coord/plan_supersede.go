package coord

import (
	"context"
	"fmt"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

const supersedeStopTimeout = 10 * time.Second

func supersedeStalePlanDispatches(ctx context.Context, q *dbgen.Queries, sup Supervisor, compatible []schedule.Part, project string) (bool, error) {
	// Each plan version applies to the whole task, including parts it replaces.
	type taskRepo struct{ task, repo string }
	desiredPlans := make(map[taskRepo]int64)
	for _, part := range compatible {
		repo := strings.TrimSpace(part.Repo)
		if part.Plan <= 0 || repo == "" || (project != "" && repo != project) {
			continue
		}
		key := taskRepo{part.Task, repo}
		desiredPlans[key] = max(desiredPlans[key], part.Plan)
	}
	if len(desiredPlans) == 0 {
		return false, nil
	}

	active, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return false, fmt.Errorf("list active dispatches for plan supersession: %w", err)
	}
	changed := false
	for _, row := range active {
		switch row.Status {
		case coordinator.DispatchQueued, coordinator.DispatchRunning, coordinator.DispatchStalled:
		default:
			continue
		}
		desiredPlan, ok := desiredPlans[taskRepo{row.TaskKey, strings.TrimSpace(row.Repo)}]
		if !ok || row.PlanVersion >= desiredPlan {
			continue
		}
		if sup != nil {
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), supersedeStopTimeout)
			_ = sup.StopDispatch(stopCtx, row.ID)
			cancel()
		}
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_, err := q.CoordinatorFinishDispatch(finishCtx, dbgen.CoordinatorFinishDispatchParams{
			ID: row.ID, Status: coordinator.DispatchStopped,
			ErrorMessage: fmt.Sprintf("Plan v%d superseded by plan v%d", row.PlanVersion, desiredPlan),
		})
		cancel()
		if err != nil {
			return changed, fmt.Errorf("finish superseded dispatch %d: %w", row.ID, err)
		}
		changed = true
	}
	return changed, nil
}
