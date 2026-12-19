package desk

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

type preparedDispatchLaunch struct {
	repo gitcheck.Repository
	q    *dbgen.Queries
	spec managedDispatchSpec
}

func (s *DeskCoordinatorSupervisor) prepareDispatchLaunch(ctx context.Context, d CoordinatorDispatch, profile coordinator.RunnerProfile) (preparedDispatchLaunch, error) {
	var zero preparedDispatchLaunch
	if s.app == nil || s.app.db == nil {
		return zero, errors.New("база данных не инициализирована")
	}
	q := dbgen.New(s.app.db)
	if err := s.checkOrSyncBreaker(ctx, q); err != nil {
		return zero, err
	}
	repo, err := s.resolveDispatchRepo(d.Repo)
	if err != nil {
		return zero, err
	}
	taskID, err := s.resolveDispatchTaskID(ctx, d)
	if err != nil {
		return zero, err
	}
	iso, err := coordinator.LoadIsolation(s.app.coordinatorEngine().resolvedConfigDir(), s.app.project, d.ProfileID)
	if err != nil {
		return zero, err
	}
	binary := profile.Binary
	if iso != nil {
		binary = "docker"
	}
	binPath, err := s.resolveBinary(binary)
	if err != nil {
		s.breaker.RecordFailure(err)
		return zero, err
	}
	return preparedDispatchLaunch{
		repo: repo, q: q,
		spec: managedDispatchSpec{isolation: iso, dispatch: d, profile: profile, taskID: taskID, binPath: binPath, repoPath: repo.Path},
	}, nil
}

func (s *DeskCoordinatorSupervisor) registerAndLaunchDispatch(
	ctx context.Context, launch preparedDispatchLaunch, resumeMeta *resumeFallbackMeta,
	buildPrompt func(workRunID int64, holder string) (string, error),
) error {
	spec := launch.spec
	cleanupWorktree := func() {
		if !spec.resumed {
			cleanupRunnerWorktree(spec.repoPath, spec.wtPath, spec.branch)
		}
	}
	holder, err := parseHolder(spec.dispatch.Holder, true)
	if err != nil {
		cleanupWorktree()
		return err
	}
	spec.holder = holder
	spec.workRunID, err = s.startWorkRun(ctx, launch.q, spec.dispatch, spec.taskID, spec.holder, spec.wtPath, spec.branch, spec.baseSHA)
	if err != nil {
		cleanupWorktree()
		if !errors.Is(err, stale) && !isStartWorkRunPathConflict(err) {
			s.breaker.RecordFailure(err)
		}
		return err
	}
	rollback := func() {
		s.app.stopRunnerWorkRunBestEffort(spec.taskID, spec.workRunID, spec.holder)
		cleanupWorktree()
	}

	spec.prompt, err = buildPrompt(spec.workRunID, spec.holder)
	if err != nil {
		rollback()
		return err
	}
	logStream, logPath, err := s.logs.Open(spec.dispatch.ID)
	if err != nil {
		rollback()
		return err
	}
	spec.logStream = logStream
	ad, err := s.launchManagedDispatch(spec)
	if err != nil {
		logStream.Close()
		rollback()
		s.breaker.RecordFailure(err)
		return err
	}
	ad.resumeMeta = resumeMeta
	if err := s.activateDispatch(ctx, launch.q, ad, logPath); err != nil {
		rollback()
		return err
	}
	return nil
}

func (s *DeskCoordinatorSupervisor) resolveDispatchRepo(repoKey string) (gitcheck.Repository, error) {
	key := strings.TrimSpace(repoKey)
	if key == "" {
		key = s.app.project
	}
	if key != "" && key == s.app.project {
		if repo, ok := s.app.activeRepo(); ok {
			return repo, nil
		}
	}
	repo, ok := s.app.repos[key]
	if !ok {
		return gitcheck.Repository{}, fmt.Errorf("репозиторий %q не подключён", key)
	}
	return repo, nil
}

func (s *DeskCoordinatorSupervisor) resolveDispatchTaskID(ctx context.Context, d CoordinatorDispatch) (string, error) {
	if uuidPattern.MatchString(strings.TrimSpace(d.TaskID)) {
		return strings.TrimSpace(d.TaskID), nil
	}
	taskID, _, err := s.app.resolveRunnerTask(ctx, d.TaskKey)
	return taskID, err
}

func (s *DeskCoordinatorSupervisor) resolveBinary(binary string) (string, error) {
	coord := s.app.coordinatorEngine()
	coord.mu.RLock()
	look := coord.lookPath
	coord.mu.RUnlock()
	if look == nil {
		look = exec.LookPath
	}
	resolved, err := look(binary)
	if err != nil {
		return "", fmt.Errorf("бинарный файл CLI-агента %q не найден в PATH", binary)
	}
	return resolved, nil
}

func (s *DeskCoordinatorSupervisor) startWorkRun(
	ctx context.Context, q *dbgen.Queries, d CoordinatorDispatch, taskID, holder, wtPath, branch, baseSHA string,
) (int64, error) {
	if d.PlanVersion <= 0 {
		return 0, stale
	}
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		return 0, err
	}
	res, err := s.app.change(ctx, Command{
		Action: "start", Rev: rev, Task: taskID, Part: d.PartKey, Plan: int(d.PlanVersion),
		Holder: holder, Root: wtPath, Branch: branch, SHA: baseSHA,
	})
	if err != nil {
		return 0, err
	}
	return res.Run, nil
}

func (s *DeskCoordinatorSupervisor) buildPrompt(
	ctx context.Context, q *dbgen.Queries, d CoordinatorDispatch,
	taskID string, workRunID int64, holder, wtPath, branch, baseRef string,
) (string, error) {
	in := s.buildEnrichedPromptInput(ctx, q, d, taskID, workRunID, holder, wtPath, branch, baseRef)
	return coordinator.BuildDispatchPromptWithRedactions(in, s.app.operatorToken, s.app.connectorToken)
}
