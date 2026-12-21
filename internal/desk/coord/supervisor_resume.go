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
			_ = sup.StopDispatch(ctx, id)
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
	_ = q.CoordinatorDeletePendingForTaskPart(ctx, dbgen.CoordinatorDeletePendingForTaskPartParams{
		TaskKey: prev.TaskKey, PartKey: prev.PartKey,
	})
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
	if prev.InterruptedByRestart {
		_, _ = crash.CrashClaimDispatchResume(ctx, crashdb.CrashClaimDispatchResumeParams{
			ID: prev.ID, ResumedByDispatchID: &created.ID,
		})
	}
	c.ResumeViaSupervisor(ctx, q, sup, created, prev, profile, req.Prompt)
	if refreshed, getErr := q.CoordinatorGetDispatchByID(ctx, created.ID); getErr == nil {
		created = refreshed
	}
	rev, _ := q.GetDeskRev(ctx)
	publish(deskkit.StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return MapDispatchRow(created, c.reportErr), nil
}

func (c Dispatcher) ResumeViaSupervisor(
	ctx context.Context, q *dbgen.Queries, sup Supervisor,
	row, prev dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, operatorNote string,
) bool {
	var errMsg string
	switch {
	case sup == nil:
		errMsg = "супервизор координатора не подключён"
	default:
		if resumer, ok := sup.(coordinatorResumeSupervisor); ok {
			if err := resumer.ResumeDispatch(ctx, MapDispatchRow(row, c.reportErr), MapDispatchRow(prev, c.reportErr), profile, operatorNote); err != nil {
				errMsg = err.Error()
			}
		} else if err := sup.StartDispatch(ctx, MapDispatchRow(row, c.reportErr), profile); err != nil {
			errMsg = err.Error()
		}
	}
	if errMsg != "" {
		_, _ = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: row.ID, Status: coordinator.DispatchFailed, ErrorMessage: errMsg,
		})
		c.recordPreLaunchFailure(ctx, q, sup, row, profile, errMsg)
		return false
	}
	return true
}
