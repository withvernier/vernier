package coord

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

const supersedeStopTimeout = 10 * time.Second

type supersedeTaskRepo struct{ task, repo string }

type supersededWorktreeRecycler interface {
	RecycleDispatchWorktree(ctx context.Context, repoKey, wtPath, branch string) bool
}

func supersedeStalePlanDispatches(
	ctx context.Context, q *dbgen.Queries, sup Supervisor,
	compatible []schedule.Part, project string, taskMaps ...map[string]schedule.Task,
) (bool, error) {
	// Each approved plan version applies to the whole task, including parts excluded from compatible by active runs.
	desiredPlans := buildDesiredPlans(compatible, project, taskMaps)
	if len(desiredPlans) == 0 {
		return false, nil
	}

	active, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return false, fmt.Errorf("list active dispatches for plan supersession: %w", err)
	}
	changed := false
	stoppedIDs := make(map[int64]struct{})
	for _, row := range active {
		switch row.Status {
		case coordinator.DispatchQueued, coordinator.DispatchRunning, coordinator.DispatchStalled:
		default:
			continue
		}
		desiredPlan, ok := desiredPlans[supersedeTaskRepo{strings.TrimSpace(row.TaskKey), strings.TrimSpace(row.Repo)}]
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
		stoppedIDs[row.ID] = struct{}{}
		recycleSupersededWorktree(ctx, sup, row, active, stoppedIDs)
		changed = true
	}
	return changed, nil
}

func buildDesiredPlans(compatible []schedule.Part, project string, taskMaps []map[string]schedule.Task) map[supersedeTaskRepo]int64 {
	project = strings.TrimSpace(project)
	desiredPlans := make(map[supersedeTaskRepo]int64)
	for _, part := range compatible {
		taskKey := strings.TrimSpace(part.Task)
		repo := strings.TrimSpace(part.Repo)
		if part.Plan <= 0 || taskKey == "" || repo == "" || (project != "" && repo != project) {
			continue
		}
		key := supersedeTaskRepo{taskKey, repo}
		desiredPlans[key] = max(desiredPlans[key], part.Plan)
	}
	for _, taskByKey := range taskMaps {
		for mapKey, task := range taskByKey {
			if task.Kind == "group" || task.Verdict != "approve" || task.Plan <= 0 {
				continue
			}
			repo := strings.TrimSpace(task.Repo)
			if repo == "" || (project != "" && repo != project) {
				continue
			}
			taskKey := strings.TrimSpace(mapKey)
			if taskKey == "" && task.Number > 0 {
				taskKey = strings.TrimSpace(task.Key())
			}
			if taskKey == "" {
				continue
			}
			key := supersedeTaskRepo{taskKey, repo}
			desiredPlans[key] = max(desiredPlans[key], task.Plan)
		}
	}
	return desiredPlans
}

func recycleSupersededWorktree(
	ctx context.Context, sup Supervisor, row dbgen.CoordinatorDispatch,
	active []dbgen.CoordinatorDispatch, stoppedIDs map[int64]struct{},
) {
	if sup == nil {
		return
	}
	recycler, ok := sup.(supersededWorktreeRecycler)
	if !ok {
		return
	}
	wtPath := strings.TrimSpace(row.WorktreePath)
	branch := strings.TrimSpace(row.Branch)
	if wtPath == "" || branch == "" {
		return
	}
	targetKey := canonicalSupersedeWorktreePath(wtPath)
	for _, other := range active {
		if other.ID == row.ID || other.Status == coordinator.DispatchStopped {
			continue
		}
		if _, stopped := stoppedIDs[other.ID]; stopped {
			continue
		}
		if otherWT := strings.TrimSpace(other.WorktreePath); otherWT != "" && canonicalSupersedeWorktreePath(otherWT) == targetKey {
			return
		}
	}
	recycleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), CleanupGitTimeout)
	defer cancel()
	recycler.RecycleDispatchWorktree(recycleCtx, strings.TrimSpace(row.Repo), wtPath, branch)
}

func canonicalSupersedeWorktreePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(trimmed)
}
