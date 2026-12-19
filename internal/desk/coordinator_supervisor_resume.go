package desk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"

	"github.com/jackc/pgx/v5"
)

type coordinatorResumeSupervisor interface {
	ResumeDispatch(ctx context.Context, d, prev CoordinatorDispatch, profile coordinator.RunnerProfile, operatorNote string) error
}

func (c *deskCoordinator) resumeDispatch(ctx context.Context, id int64, req CoordinatorResumeRequest) (CoordinatorDispatch, error) {
	q := dbgen.New(c.app.db)
	prev, err := q.CoordinatorGetDispatchByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorDispatch{}, errDispatchNotFound
	}
	if err != nil {
		return CoordinatorDispatch{}, err
	}
	if prev.Status == coordinator.DispatchStalled {
		if sup := c.resolveSupervisor(); sup != nil {
			_ = sup.StopDispatch(ctx, id)
		}
		prev, err = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: id, Status: coordinator.DispatchStopped, ErrorMessage: "Продолжение зависшей сессии оператором",
		})
		if err != nil {
			return CoordinatorDispatch{}, err
		}
	} else if prev.Status != coordinator.DispatchFailed && prev.Status != coordinator.DispatchStopped {
		return CoordinatorDispatch{}, problem(fmt.Sprintf("Продолжить можно только failed/stopped/stalled запуск (текущий статус: %s)", prev.Status))
	}
	if strings.TrimSpace(prev.WorktreePath) == "" || strings.TrimSpace(prev.Branch) == "" {
		return CoordinatorDispatch{}, problem("У запуска отсутствует сохранённый worktree или ветка — используйте retry")
	}
	if info, statErr := os.Stat(prev.WorktreePath); statErr != nil || !info.IsDir() {
		return CoordinatorDispatch{}, problem("Сохранённый worktree больше не существует на диске — используйте retry")
	}

	c.mu.RLock()
	runnersCfg, lookPath, sup := c.runnersCfg, c.lookPath, c.supervisor
	c.mu.RUnlock()
	profileID := strings.TrimSpace(req.ProfileID)
	if profileID == "" {
		profileID = prev.ProfileID
	}
	resolvedID, profile, ok := coordinator.ResolveProfile(runnersCfg, profileID, lookPath)
	if !ok {
		return CoordinatorDispatch{}, problem(fmt.Sprintf("Профиль CLI-агента %q не найден", profileID))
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
		Holder: buildCoordinatorHolder(resolvedID, prev.TaskKey, prev.PartKey), BaseRef: prev.BaseRef,
		StackBasePart: prev.StackBasePart, StackBaseBranch: prev.StackBaseBranch, StackBaseSha: prev.StackBaseSha,
		Branch: prev.Branch, WorktreePath: prev.WorktreePath, ProviderSessionID: resumeSessionID,
		TriggerEvent: "resume", TriggerRev: prev.TriggerRev, Paths: prev.Paths,
	})
	if err != nil {
		return CoordinatorDispatch{}, problem(fmt.Sprintf("Не удалось поставить продолжение в очередь: %v", err))
	}
	if prev.InterruptedByRestart {
		_, _ = crashdb.New(c.app.db).CrashClaimDispatchResume(ctx, crashdb.CrashClaimDispatchResumeParams{
			ID: prev.ID, ResumedByDispatchID: &created.ID,
		})
	}
	c.resumeViaSupervisor(ctx, q, sup, created, prev, profile, req.Prompt)
	if refreshed, getErr := q.CoordinatorGetDispatchByID(ctx, created.ID); getErr == nil {
		created = refreshed
	}
	rev, _ := q.GetDeskRev(ctx)
	c.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return mapDispatchRow(created), nil
}

func (c *deskCoordinator) resumeViaSupervisor(
	ctx context.Context, q *dbgen.Queries, sup CoordinatorSupervisor,
	row, prev dbgen.CoordinatorDispatch, profile coordinator.RunnerProfile, operatorNote string,
) bool {
	var errMsg string
	switch {
	case sup == nil:
		errMsg = "супервизор координатора не подключён"
	default:
		if resumer, ok := sup.(coordinatorResumeSupervisor); ok {
			if err := resumer.ResumeDispatch(ctx, mapDispatchRow(row), mapDispatchRow(prev), profile, operatorNote); err != nil {
				errMsg = err.Error()
			}
		} else if err := sup.StartDispatch(ctx, mapDispatchRow(row), profile); err != nil {
			errMsg = err.Error()
		}
	}
	if errMsg != "" {
		_, _ = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: row.ID, Status: coordinator.DispatchFailed, ErrorMessage: errMsg,
		})
		return false
	}
	return true
}

// ResumeDispatch continues a failed/stopped/stalled dispatch in its preserved worktree and branch.
func (s *DeskCoordinatorSupervisor) ResumeDispatch(
	ctx context.Context, d, prev CoordinatorDispatch, profile coordinator.RunnerProfile, operatorNote string,
) error {
	launch, err := s.prepareDispatchLaunch(ctx, d, profile)
	if err != nil {
		return err
	}
	wtPath, headSHA, gitStatus, err := validateResumeWorktree(ctx, launch.repo, d.WorktreePath, d.Branch)
	if err != nil {
		return err
	}
	baseRef := resolveDispatchBaseRef(d, launch.repo.Branch)
	sessionID := strings.TrimSpace(d.ProviderSessionID)
	if launch.spec.isolation != nil {
		// Containers have no persistent provider sessions. Resume from the worktree only.
		sessionID = ""
	}
	hasNativeSession := sessionID != "" && coordinator.SupportsNativeResume(profile)
	launch.spec.wtPath, launch.spec.branch, launch.spec.baseSHA = wtPath, d.Branch, headSHA
	launch.spec.resumeSessionID, launch.spec.resumed = sessionID, true
	var resumeMeta *resumeFallbackMeta
	if sessionID != "" {
		resumeMeta = &resumeFallbackMeta{
			dispatch: d, prev: prev, profile: profile, binPath: launch.spec.binPath,
			operatorNote: operatorNote, resumeSessionID: sessionID,
		}
	}
	return s.registerAndLaunchDispatch(ctx, launch, resumeMeta, func(workRunID int64, holder string) (string, error) {
		return s.buildResumePrompt(ctx, launch.q, d, prev, launch.spec.taskID, workRunID, holder, wtPath, d.Branch, baseRef, gitStatus, operatorNote, hasNativeSession)
	})
}

func (s *DeskCoordinatorSupervisor) buildResumePrompt(
	ctx context.Context, q *dbgen.Queries, d, prev CoordinatorDispatch,
	taskID string, workRunID int64, holder, wtPath, branch, baseRef, gitStatus, operatorNote string, hasProviderSession bool,
) (string, error) {
	in := s.buildEnrichedPromptInput(ctx, q, d, taskID, workRunID, holder, wtPath, branch, baseRef)
	return coordinator.BuildResumePromptWithRedactions(coordinator.ResumePromptInput{
		PromptInput:          in,
		HasProviderSession:   hasProviderSession,
		PreviousStatus:       prev.Status,
		PreviousError:        prev.ErrorMessage,
		InterruptedByRestart: prev.InterruptedByRestart,
		GitStatusSummary:     gitStatus,
		OperatorNote:         operatorNote,
	}, s.app.operatorToken, s.app.connectorToken)
}

func (s *DeskCoordinatorSupervisor) tryFallbackResumeWorktreeOnly(ad *activeDispatch, res coordinator.RunResult) bool {
	if ad == nil || !ad.resumed || ad.resumeMeta == nil || ad.resumeMeta.fallbackAttempted {
		return false
	}
	if strings.TrimSpace(ad.resumeMeta.resumeSessionID) == "" || !isFastFailedDispatch(res, coordinator.DispatchFailed, false, s.fastFailCleanupWindow()) {
		return false
	}
	meta := ad.resumeMeta
	meta.fallbackAttempted, meta.resumeSessionID = true, ""
	ad.logStream.Append(coordinator.StreamStderr, "stale provider session failed quickly; falling back to worktree-only resume")
	ctx, cancel := context.WithTimeout(context.Background(), coordCleanupGitTimeout)
	defer cancel()
	gitStatus, _ := runCoordGitOutput(ctx, ad.worktreePath, "status", "--short")
	q := dbgen.New(s.app.db)
	d := meta.dispatch
	d.ProviderSessionID = ""
	repo, err := s.resolveDispatchRepo(d.Repo)
	if err != nil {
		return false
	}
	prompt, err := s.buildResumePrompt(ctx, q, d, meta.prev, ad.taskID, ad.workRunID, ad.holder, ad.worktreePath, ad.branch, resolveDispatchBaseRef(d, repo.Branch), gitStatus, meta.operatorNote, false)
	if err != nil {
		return false
	}
	fallbackAD, err := s.launchManagedDispatch(managedDispatchSpec{
		dispatch: d, profile: meta.profile, binPath: meta.binPath, taskID: ad.taskID, workRunID: ad.workRunID,
		holder: ad.holder, repoPath: ad.repoPath, wtPath: ad.worktreePath, branch: ad.branch, baseSHA: ad.baseSHA,
		prompt: prompt, resumeSessionID: "", resumed: true, logStream: ad.logStream,
	})
	if err != nil {
		return false
	}
	ad.swapRuntime(fallbackAD.proc, fallbackAD.watchdog)
	_ = crashdb.New(s.app.db).CrashUpdateDispatchRunningProcess(ctx, crashdb.CrashUpdateDispatchRunningProcessParams{
		ID: ad.id, Pid: int32(fallbackAD.proc.PID()), Pgid: int32(fallbackAD.proc.PGID()),
	})
	fallbackAD.watchdog.Start(context.Background())
	s.publishCoordinatorEvent("coordinator", ad.id)
	return true
}
