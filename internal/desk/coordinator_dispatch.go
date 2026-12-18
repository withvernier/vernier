package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func (c *deskCoordinator) syncCompatibleDispatches(
	ctx context.Context, q *dbgen.Queries, settings dbgen.CoordinatorSetting,
	compatible []schedule.Part, taskByKey map[string]schedule.Task, triggerKind string, rev int64,
) (bool, error) {
	if settings.Mode == coordinator.ModePaused {
		return false, nil
	}
	c.mu.RLock()
	runnersCfg, lookPath, sup := c.runnersCfg, c.lookPath, c.supervisor
	c.mu.RUnlock()

	profileID, profile, hasProfile := coordinator.ResolveProfile(runnersCfg, settings.DefaultProfile, lookPath)
	runningCount, err := q.CoordinatorCountRunningDispatches(ctx)
	if err != nil {
		return false, err
	}
	waveUsed := settings.WaveUsed
	changed := false
	for _, part := range compatible {
		blocked, err := c.isPartBlockedForPlan(ctx, q, part)
		if err != nil {
			return changed, err
		}
		if blocked {
			continue
		}
		if settings.Mode == coordinator.ModeArmed && runningCount < settings.MaxParallel && !waveBudgetExhausted(waveUsed, settings.WaveBudget) {
			settings.WaveUsed = waveUsed
			resumed, newWave, resumeErr := c.tryAutoResumeCompatiblePart(ctx, q, part, settings, runnersCfg, lookPath, sup, rev, &runningCount)
			if resumeErr != nil {
				return changed, resumeErr
			}
			if resumed {
				waveUsed, changed = newWave, true
				continue
			}
		}
		row, err := q.CoordinatorUpsertPendingDispatch(ctx, buildPendingDispatchParams(taskByKey[part.Task], part, profileID, triggerKind, rev))
		if err != nil {
			return changed, err
		}
		changed = true
		if settings.Mode != coordinator.ModeArmed || row.Status != coordinator.DispatchPendingConfirm {
			continue
		}
		if runningCount >= settings.MaxParallel || waveBudgetExhausted(waveUsed, settings.WaveBudget) {
			continue
		}
		approved, err := q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{
			ID: row.ID, ProfileID: profileID, Holder: buildCoordinatorHolder(profileID, part.Task, part.Part),
		})
		if err != nil {
			return changed, err
		}
		upd, err := q.CoordinatorIncrementWaveUsed(ctx)
		if err != nil {
			return changed, err
		}
		waveUsed = upd.WaveUsed
		runningCount++
		if !c.startViaSupervisor(ctx, q, sup, approved, profile, hasProfile) {
			runningCount--
		}
	}
	return changed, nil
}

func buildPendingDispatchParams(t schedule.Task, part schedule.Part, profileID, triggerKind string, rev int64) dbgen.CoordinatorUpsertPendingDispatchParams {
	var taskID *string
	if uuidPattern.MatchString(t.ID) {
		idCopy := t.ID
		taskID = &idCopy
	}
	baseRef, sbPart, sbBranch, sbSHA := t.Branch, "", "", ""
	if part.StackBase != nil {
		sbPart, sbBranch, sbSHA = part.StackBase.Part, part.StackBase.Branch, part.StackBase.SHA
		if sbBranch != "" {
			baseRef = sbBranch
		} else if sbSHA != "" {
			baseRef = sbSHA
		}
	}
	pathsJSON, err := json.Marshal(part.Paths)
	logNonFatalErr("coordinator.marshal_dispatch_paths", err)
	if len(pathsJSON) == 0 {
		pathsJSON = []byte("[]")
	}
	return dbgen.CoordinatorUpsertPendingDispatchParams{
		TaskID: taskID, TaskKey: part.Task, TaskTitle: part.Title, PartKey: part.Part,
		PlanVersion: part.Plan, Repo: part.Repo, Priority: int32(schedule.Priority(part.Title)),
		ProfileID: profileID, BaseRef: baseRef, StackBasePart: sbPart, StackBaseBranch: sbBranch,
		StackBaseSha: sbSHA, TriggerEvent: triggerKind, TriggerRev: rev, Paths: pathsJSON,
	}
}

func (c *deskCoordinator) startViaSupervisor(ctx context.Context, q *dbgen.Queries, sup CoordinatorSupervisor, row dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, hasProfile bool) bool {
	var errMsg string
	switch {
	case sup == nil:
		errMsg = "супервизор координатора не подключён"
	case !hasProfile:
		errMsg = "не найден доступный профиль CLI-агента"
	default:
		if err := sup.StartDispatch(ctx, mapDispatchRow(row), profile); err != nil {
			errMsg = err.Error()
		}
	}
	if errMsg != "" {
		_, finishErr := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{ID: row.ID, Status: coordinator.DispatchFailed, ErrorMessage: errMsg})
		logNonFatalErrf(finishErr, "coordinator.finish_dispatch(id=%d)", row.ID)
		return false
	}
	return true
}

func buildCoordinatorHolder(profileID, taskKey, partKey string) string {
	prefix := strings.TrimSpace(profileID)
	if prefix == "" {
		prefix = "coord"
	}
	return strings.ToLower(fmt.Sprintf("%s-%s-%s", prefix, taskKey, partKey))
}

func mapDispatchRow(r dbgen.CoordinatorDispatch) CoordinatorDispatch {
	var paths []string
	if len(r.Paths) > 0 {
		logNonFatalErrf(json.Unmarshal(r.Paths, &paths), "coordinator.unmarshal_dispatch_paths(id=%d)", r.ID)
	}
	if paths == nil {
		paths = []string{}
	}
	var taskID string
	if r.TaskID != nil {
		taskID = *r.TaskID
	}
	var exitCode *int
	if r.ExitCode != nil {
		v := int(*r.ExitCode)
		exitCode = &v
	}
	return CoordinatorDispatch{
		ID: r.ID, TaskID: taskID, TaskKey: r.TaskKey, TaskTitle: r.TaskTitle, PartKey: r.PartKey,
		PlanVersion: r.PlanVersion, Repo: r.Repo, Priority: int(r.Priority), ProfileID: r.ProfileID,
		Holder: r.Holder, Status: r.Status, BaseRef: r.BaseRef, StackBasePart: r.StackBasePart,
		StackBaseBranch: r.StackBaseBranch, StackBaseSHA: r.StackBaseSha, WorkRunID: r.WorkRunID,
		Branch: r.Branch, WorktreePath: r.WorktreePath, PID: int(r.Pid), ExitCode: exitCode,
		LogPath: r.LogPath, ErrorMessage: r.ErrorMessage, ProviderSessionID: r.ProviderSessionID,
		InterruptedByRestart: r.InterruptedByRestart, TriggerEvent: r.TriggerEvent,
		TriggerRev: r.TriggerRev, Paths: paths, CreatedAt: r.CreatedAt, StartedAt: r.StartedAt,
		LastActivityAt: r.LastActivityAt, EndedAt: r.EndedAt, UpdatedAt: r.UpdatedAt,
	}
}

func waveBudgetExhausted(waveUsed, waveBudget int32) bool {
	return waveBudget > 0 && waveUsed >= waveBudget
}

func (c *deskCoordinator) isPartBlockedForPlan(ctx context.Context, q *dbgen.Queries, part schedule.Part) (bool, error) {
	skipped, err := q.CoordinatorHasSkippedForPlan(ctx, dbgen.CoordinatorHasSkippedForPlanParams{
		TaskKey: part.Task, PartKey: part.Part, PlanVersion: part.Plan,
	})
	if err != nil || skipped {
		return skipped, err
	}
	return c.isPartRetryCapReached(ctx, q, part.Task, part.Part, part.Plan)
}

func (c *deskCoordinator) isPartRetryCapReached(ctx context.Context, q *dbgen.Queries, taskKey, partKey string, planVersion int64) (bool, error) {
	rows, err := q.CoordinatorListDispatches(ctx, 256)
	if err != nil {
		return false, err
	}
	failed := 0
	for _, row := range rows {
		if row.TaskKey == taskKey && row.PartKey == partKey && row.PlanVersion == planVersion && row.Status == coordinator.DispatchFailed {
			failed++
			if failed >= coordinatorPartRetryCap {
				return true, nil
			}
		}
	}
	return false, nil
}

func isUnsubmittedPartState(state string) bool {
	switch strings.TrimSpace(state) {
	case "missing", "returned", "stale", "resubmit":
		return true
	default:
		return false
	}
}
