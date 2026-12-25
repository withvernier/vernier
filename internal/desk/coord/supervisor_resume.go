package coord

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

type coordinatorResumeSupervisor interface {
	ResumeDispatch(ctx context.Context, d, prev coordinator.Dispatch, profile coordinator.RunnerProfile, operatorNote string) error
}

func Resume(ctx context.Context, dispatcher func() Dispatcher, q *dbgen.Queries, crash *crashdb.Queries, id int64, req coordinator.ResumeRequest, publish func(deskkit.StreamEvent)) (coordinator.Dispatch, error) {
	prev, err := q.CoordinatorGetDispatchByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return coordinator.Dispatch{}, ErrDispatchNotFound
	}
	if err != nil {
		return coordinator.Dispatch{}, err
	}
	if prev.Status == coordinator.DispatchStalled {
		if sup := dispatcher().Supervisor; sup != nil {
			pgops.LogNonFatalErrf(sup.StopDispatch(ctx, id), "coord.resume.stop_stalled_dispatch(id=%d)", id)
		}
		prev, err = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: id, Status: coordinator.DispatchStopped, ErrorMessage: "Продолжение зависшей сессии оператором",
		})
		if err != nil {
			return coordinator.Dispatch{}, err
		}
	} else if prev.Status != coordinator.DispatchFailed && prev.Status != coordinator.DispatchStopped {
		return coordinator.Dispatch{}, deskkit.Problem(fmt.Sprintf("Продолжить можно только failed/stopped/stalled запуск (текущий статус: %s)", prev.Status))
	}
	if strings.TrimSpace(prev.WorktreePath) == "" || strings.TrimSpace(prev.Branch) == "" {
		return coordinator.Dispatch{}, deskkit.Problem("У запуска отсутствует сохранённый worktree или ветка — используйте retry")
	}
	if info, statErr := os.Stat(prev.WorktreePath); statErr != nil || !info.IsDir() {
		return coordinator.Dispatch{}, deskkit.Problem("Сохранённый worktree больше не существует на диске — используйте retry")
	}

	// StopDispatch may block while the operator reloads the runner configuration.
	c := dispatcher()
	runnersCfg, lookPath, sup := c.Runners, c.lookPathFn(), c.Supervisor
	profileID := strings.TrimSpace(req.ProfileID)
	if profileID == "" {
		profileID = prev.ProfileID
	}
	resolvedID, profile, ok := coordinator.ResolveProfile(runnersCfg, profileID, lookPath)
	if !ok {
		return coordinator.Dispatch{}, deskkit.Problem(fmt.Sprintf("Профиль CLI-агента %q не найден", profileID))
	}
	resumeSessionID := strings.TrimSpace(prev.ProviderSessionID)
	if prev.ProfileID != "" && resolvedID != prev.ProfileID {
		resumeSessionID = ""
	}
	if err := CheckParallelCapacity(ctx, q); err != nil {
		return coordinator.Dispatch{}, err
	}
	if err := q.CoordinatorDeletePendingForTaskPart(ctx, dbgen.CoordinatorDeletePendingForTaskPartParams{
		TaskKey: prev.TaskKey, PartKey: prev.PartKey,
	}); err != nil {
		return coordinator.Dispatch{}, fmt.Errorf("не удалось очистить ожидающие запуски перед продолжением: %w", err)
	}
	created, err := q.CoordinatorInsertQueuedResume(ctx, dbgen.CoordinatorInsertQueuedResumeParams{
		TaskID: prev.TaskID, TaskKey: prev.TaskKey, TaskTitle: prev.TaskTitle, PartKey: prev.PartKey,
		PlanVersion: prev.PlanVersion, Repo: prev.Repo, Priority: prev.Priority, ProfileID: resolvedID,
		Holder: Holder(resolvedID, prev.TaskKey, prev.PartKey), BaseRef: prev.BaseRef,
		StackBasePart: prev.StackBasePart, StackBaseBranch: prev.StackBaseBranch, StackBaseSha: prev.StackBaseSha,
		Branch: prev.Branch, WorktreePath: prev.WorktreePath, ProviderSessionID: resumeSessionID,
		TriggerEvent: "resume", TriggerRev: prev.TriggerRev, Paths: prev.Paths,
	})
	if err != nil {
		return coordinator.Dispatch{}, deskkit.Problem(fmt.Sprintf("Не удалось поставить продолжение в очередь: %v", err))
	}
	if err := validateResumeDispatchPair(created, prev); err != nil {
		c.finishPreLaunchFailure(ctx, q, sup, created, profile, err)
		return coordinator.Dispatch{}, err
	}
	if prev.InterruptedByRestart {
		_, err := crash.CrashClaimDispatchResume(ctx, crashdb.CrashClaimDispatchResumeParams{
			ID: prev.ID, ResumedByDispatchID: &created.ID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				err = deskkit.Conflict(fmt.Sprintf("Запуск %d уже продолжен", prev.ID), err)
			} else {
				err = fmt.Errorf("не удалось связать продолжение %d с запуском %d: %w", created.ID, prev.ID, err)
			}
			c.finishPreLaunchFailure(ctx, q, sup, created, profile, err)
			return coordinator.Dispatch{}, err
		}
	}
	c.ResumeViaSupervisor(ctx, q, sup, created, prev, profile, req.Prompt)
	if refreshed, getErr := q.CoordinatorGetDispatchByID(ctx, created.ID); getErr == nil {
		created = refreshed
	} else {
		pgops.LogNonFatalErrf(getErr, "coord.resume.refresh_dispatch(id=%d)", created.ID)
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("coord.resume.get_desk_rev", revErr)
	publish(deskkit.StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return MapDispatchRow(created, c.reportErr), nil
}

func (c Dispatcher) ResumeViaSupervisor(
	ctx context.Context, q *dbgen.Queries, sup Supervisor,
	row, prev dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, operatorNote string,
) bool {
	if err := validateResumeDispatchPair(row, prev); err != nil {
		c.finishPreLaunchFailure(ctx, q, sup, row, profile, err)
		return false
	}
	resumer, ok := sup.(coordinatorResumeSupervisor)
	if !ok {
		return c.StartViaSupervisor(ctx, q, sup, row, profile, true)
	}
	launchCtx, cancel := newDispatchLaunchContext(ctx)
	err := resumer.ResumeDispatch(launchCtx, MapDispatchRow(row, c.reportErr), MapDispatchRow(prev, c.reportErr), profile, operatorNote)
	cancel()
	if err != nil {
		c.finishPreLaunchFailure(ctx, q, sup, row, profile, err)
		return false
	}
	return true
}

func validateResumeDispatchPair(row, prev dbgen.CoordinatorDispatch) error {
	if row.TaskKey != prev.TaskKey || row.PartKey != prev.PartKey {
		return fmt.Errorf("задача или часть продолжения %d (%s/%s) не совпадает с запуском %d (%s/%s)",
			row.ID, row.TaskKey, row.PartKey, prev.ID, prev.TaskKey, prev.PartKey)
	}
	return nil
}

// CheckParallelCapacity ensures at least one coordinator slot is free under max_parallel.
func CheckParallelCapacity(ctx context.Context, q *dbgen.Queries) error {
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return err
	}
	running, err := q.CoordinatorCountRunningDispatches(ctx)
	if err != nil {
		return err
	}
	if running >= settings.MaxParallel {
		return deskkit.Problem(fmt.Sprintf("Нет свободных мест для запуска. Лимит max_parallel=%d, занято %d", settings.MaxParallel, running))
	}
	return nil
}
