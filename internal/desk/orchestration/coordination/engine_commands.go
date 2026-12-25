package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
)

type engineDispatchRuntime struct {
	engine   *Engine
	lookPath func(string) (string, error)
}

func (r engineDispatchRuntime) LookPath(binary string) (string, error) {
	if r.lookPath == nil {
		return exec.LookPath(binary)
	}
	return r.lookPath(binary)
}

func (r engineDispatchRuntime) RetryCap() int {
	return r.engine.ExecutionConfig().EffectivePartRetryCap()
}

func (r engineDispatchRuntime) TryResume(
	ctx context.Context, q *dbgen.Queries, part schedule.Part, settings dbgen.CoordinatorSetting,
	runners coordinator.RunnersConfig, lookPath func(string) (string, error), sup coord.Supervisor,
	rev int64, runningCount *int32,
) (bool, int32, error) {
	return r.engine.tryAutoResumeCompatiblePart(ctx, q, part, settings, runners, lookPath, sup, rev, runningCount)
}

func (engineDispatchRuntime) ReportErr(op string, err error, ignored ...error) {
	pgops.LogNonFatalErr(op, err, ignored...)
}

func (r engineDispatchRuntime) ProjectKey() string {
	if r.engine == nil || r.engine.app == nil {
		return ""
	}
	return strings.TrimSpace(r.engine.app.Project)
}

func (engineDispatchRuntime) CurrentSkillSHA() string {
	return CurrentSkillSHA()
}

func (r engineDispatchRuntime) LoadRunnerHistory(ctx context.Context, project string, since, asOf time.Time, limit int) ([]coord.ReliabilityObservation, error) {
	if r.engine == nil || r.engine.app == nil || r.engine.app.DB == nil {
		return coord.RunnerHistory(ctx, nil, project, since, asOf, limit)
	}
	return coord.RunnerHistory(ctx, metricsdb.New(r.engine.app.DB), project, since, asOf, limit)
}

func (c *Engine) UpdateMode(ctx context.Context, req CoordinatorModeRequest) (CoordinatorStatusResponse, error) {
	q := dbgen.New(c.app.DB)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	cur, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	mode := cur.Mode
	if strings.TrimSpace(req.Mode) != "" {
		mode = strings.ToLower(strings.TrimSpace(req.Mode))
		if !coordinator.ValidMode(mode) {
			return CoordinatorStatusResponse{}, deskkit.Problem("Недопустимый режим координатора (разрешены: suggest, armed, paused)")
		}
	}
	maxParallel, waveBudget, defaultProfile := cur.MaxParallel, cur.WaveBudget, cur.DefaultProfile
	if req.MaxParallel != nil {
		if *req.MaxParallel < 1 || *req.MaxParallel > 32 {
			return CoordinatorStatusResponse{}, deskkit.Problem("max_parallel должен быть от 1 до 32")
		}
		maxParallel = int32(*req.MaxParallel)
	}
	if req.WaveBudget != nil {
		if *req.WaveBudget < 0 || *req.WaveBudget > 500 {
			return CoordinatorStatusResponse{}, deskkit.Problem("wave_budget должен быть от 0 до 500 (0 = без лимита волны)")
		}
		waveBudget = int32(*req.WaveBudget)
	}
	if req.DefaultProfile != nil {
		defaultProfile = strings.TrimSpace(*req.DefaultProfile)
	}
	pauseReason, pausedByBreaker := cur.PauseReason, cur.PausedByBreaker
	if mode != coordinator.ModePaused {
		pauseReason, pausedByBreaker = "", false
	} else if req.PauseReason != "" {
		pauseReason = strings.TrimSpace(req.PauseReason)
	}
	resetWave := req.ResetWave || (cur.Mode != coordinator.ModeArmed && mode == coordinator.ModeArmed)
	if _, err := q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: mode, MaxParallel: maxParallel, WaveBudget: waveBudget, DefaultProfile: defaultProfile,
		PauseReason: pauseReason, PausedByBreaker: pausedByBreaker, ResetWave: resetWave,
	}); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	status, err := c.Refresh(ctx, "mode_change", 0)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	c.app.PublishEvent(StreamEvent{Rev: status.Rev, Kind: "coordinator", Private: true})
	return status, nil
}

// Serialize capacity checks with refresh. Commit the entire batch before
// launching any process, since a launch cannot be rolled back by PostgreSQL.
func (c *Engine) reserveDispatches(ctx context.Context, ids []int64, profileID string) ([]dbgen.CoordinatorDispatch, coordinator.RunnerProfile, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	var rows []dbgen.CoordinatorDispatch
	var profile coordinator.RunnerProfile
	err := pgx.BeginFunc(ctx, c.app.DB, func(tx pgx.Tx) error {
		var err error
		rows, profile, err = c.Dispatcher().Reserve(ctx, dbgen.New(tx), ids, profileID)
		return err
	})
	return rows, profile, err
}

func (c *Engine) ApproveDispatches(ctx context.Context, ids []int64, profileID string) ([]CoordinatorDispatch, error) {
	if len(ids) == 0 {
		return nil, deskkit.Problem("Укажите хотя бы один запуск (ids)")
	}
	rows, profile, err := c.reserveDispatches(ctx, ids, profileID)
	if err != nil {
		return nil, err
	}
	q := dbgen.New(c.app.DB)
	sup := c.ResolveSupervisor()
	dispatcher := c.Dispatcher()
	out := make([]CoordinatorDispatch, 0, len(rows))
	for _, row := range rows {
		// An operator can stop a queued dispatch while the previous one starts.
		current, err := q.CoordinatorGetDispatchByID(ctx, row.ID)
		if err == nil && current.Status != coordinator.DispatchQueued {
			out = append(out, MapDispatchRow(current))
			continue
		}
		pgops.LogNonFatalErrf(err, "coordinator.approve.get_dispatch(id=%d)", row.ID)
		accepted := err == nil && dispatcher.StartViaSupervisor(ctx, q, sup, row, profile, true)
		out = append(out, dispatcher.Outcome(ctx, q, row, accepted))
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("coordinator.approve.get_desk_rev", revErr)
	c.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return out, nil
}

func (c *Engine) skipDispatches(ctx context.Context, ids []int64) ([]CoordinatorDispatch, error) {
	if len(ids) == 0 {
		return nil, deskkit.Problem("Укажите хотя бы один запуск (ids)")
	}
	q := dbgen.New(c.app.DB)
	out := make([]CoordinatorDispatch, 0, len(ids))
	for _, id := range ids {
		row, err := q.CoordinatorSkipDispatch(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			if _, lookupErr := q.CoordinatorGetDispatchByID(ctx, id); errors.Is(lookupErr, pgx.ErrNoRows) {
				return nil, errDispatchNotFound
			}
			return nil, deskkit.Problem(fmt.Sprintf("Запуск #%d уже не ожидает подтверждения", id))
		}
		if err != nil {
			return nil, err
		}
		out = append(out, MapDispatchRow(row))
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("coordinator.skip.get_desk_rev", revErr)
	c.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return out, nil
}

func (c *Engine) stopDispatch(ctx context.Context, id int64) (CoordinatorDispatch, error) {
	q := dbgen.New(c.app.DB)
	row, err := q.CoordinatorGetDispatchByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorDispatch{}, errDispatchNotFound
	}
	if err != nil {
		return CoordinatorDispatch{}, err
	}
	if sup := c.ResolveSupervisor(); sup != nil {
		pgops.LogNonFatalErrf(sup.StopDispatch(ctx, id), "coordinator.stop.stop_dispatch(id=%d)", id)
	}
	finished, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
		ID: id, Status: coordinator.DispatchStopped, ExitCode: row.ExitCode, ErrorMessage: "Остановлено оператором",
	})
	if err != nil {
		return CoordinatorDispatch{}, err
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("coordinator.stop.get_desk_rev", revErr)
	c.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return MapDispatchRow(finished), nil
}

func (c *Engine) resumeDispatch(ctx context.Context, id int64, req CoordinatorResumeRequest) (CoordinatorDispatch, error) {
	return coord.Resume(ctx, c.Dispatcher, dbgen.New(c.app.DB), crashdb.New(c.app.DB), id, req, c.app.PublishEvent)
}

func (c *Engine) retryDispatch(ctx context.Context, id int64, profileID string) (CoordinatorDispatch, error) {
	q := dbgen.New(c.app.DB)
	prev, err := q.CoordinatorGetDispatchByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorDispatch{}, errDispatchNotFound
	}
	if err != nil {
		return CoordinatorDispatch{}, err
	}
	if prev.Status == coordinator.DispatchStalled {
		if sup := c.ResolveSupervisor(); sup != nil {
			pgops.LogNonFatalErrf(sup.StopDispatch(ctx, id), "coordinator.retry.stop_stalled_dispatch(id=%d)", id)
		}
		if _, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: id, Status: coordinator.DispatchStopped, ErrorMessage: "Перезапуск зависшей сессии оператором",
		}); err != nil {
			return CoordinatorDispatch{}, err
		}
	} else if prev.Status != coordinator.DispatchFailed && prev.Status != coordinator.DispatchStopped && prev.Status != coordinator.DispatchSkipped {
		return CoordinatorDispatch{}, deskkit.Problem(fmt.Sprintf("Повторить можно только failed/stopped/stalled/skipped запуск (текущий статус: %s)", prev.Status))
	}
	c.mu.RLock()
	runnersCfg, lookPath, sup := c.runnersCfg, c.lookPath, c.supervisor
	c.mu.RUnlock()
	if strings.TrimSpace(profileID) == "" {
		profileID = prev.ProfileID
	}
	resolvedID, profile, ok := coordinator.ResolveProfile(runnersCfg, profileID, lookPath)
	if !ok {
		return CoordinatorDispatch{}, deskkit.Problem(fmt.Sprintf("Профиль CLI-агента %q не найден", profileID))
	}
	retryParams := c.buildRetryDispatchParams(ctx, prev, resolvedID)
	repoKey := strings.TrimSpace(retryParams.Repo)
	if repoKey == "" || (c.app.Project != "" && repoKey != c.app.Project) {
		return CoordinatorDispatch{}, deskkit.Problem("Повтор запуска недоступен: задача не привязана к репозиторию рабочего проекта")
	}
	created, err := c.reserveRetryDispatch(ctx, prev, retryParams)
	if err != nil {
		return CoordinatorDispatch{}, err
	}
	c.recycleReplacedDispatchWorktree(ctx, q, sup, prev, created.ID)
	if !c.Dispatcher().StartViaSupervisor(ctx, q, sup, created, profile, true) {
		if refreshed, getErr := q.CoordinatorGetDispatchByID(ctx, created.ID); getErr == nil {
			created = refreshed
		} else {
			pgops.LogNonFatalErrf(getErr, "coordinator.retry.refresh_dispatch(id=%d)", created.ID)
		}
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("coordinator.retry.get_desk_rev", revErr)
	c.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return MapDispatchRow(created), nil
}

func (c *Engine) reserveRetryDispatch(ctx context.Context, prev dbgen.CoordinatorDispatch, retryParams dbgen.CoordinatorInsertQueuedRetryParams) (dbgen.CoordinatorDispatch, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	var created dbgen.CoordinatorDispatch
	err := pgx.BeginFunc(ctx, c.app.DB, func(tx pgx.Tx) error {
		txq := dbgen.New(tx)
		if err := coord.CheckParallelCapacity(ctx, txq); err != nil {
			return err
		}
		if err := txq.CoordinatorDeletePendingForTaskPart(ctx, dbgen.CoordinatorDeletePendingForTaskPartParams{
			TaskKey: prev.TaskKey, PartKey: prev.PartKey,
		}); err != nil {
			return err
		}
		var err error
		created, err = txq.CoordinatorInsertQueuedRetry(ctx, retryParams)
		return err
	})
	return created, err
}

func (c *Engine) buildRetryDispatchParams(ctx context.Context, prev dbgen.CoordinatorDispatch, resolvedID string) dbgen.CoordinatorInsertQueuedRetryParams {
	params := dbgen.CoordinatorInsertQueuedRetryParams{
		TaskID: prev.TaskID, TaskKey: prev.TaskKey, TaskTitle: prev.TaskTitle, PartKey: prev.PartKey,
		PlanVersion: prev.PlanVersion, Repo: prev.Repo, Priority: prev.Priority, ProfileID: resolvedID,
		Holder: coord.Holder(resolvedID, prev.TaskKey, prev.PartKey), BaseRef: prev.BaseRef,
		StackBasePart: prev.StackBasePart, StackBaseBranch: prev.StackBaseBranch, StackBaseSha: prev.StackBaseSha,
		TriggerEvent: "retry", TriggerRev: prev.TriggerRev, Paths: prev.Paths,
	}
	snap, err := c.LoadScheduleSnapshot(ctx)
	if err != nil {
		return params
	}
	task, part, ok := findRetryTaskPart(snap, prev)
	if !ok {
		return params
	}
	if deskkit.IsUUID(task.ID) {
		idCopy := task.ID
		params.TaskID = &idCopy
	}
	params.TaskTitle = task.Title
	params.PlanVersion = task.Plan
	params.Repo = task.Repo
	params.Priority = int32((schedule.Part{Title: task.Title, Priority: task.Priority}).PriorityTier())
	params.TriggerRev = snap.Rev
	pathsJSON, mErr := json.Marshal(part.Paths)
	pgops.LogNonFatalErr("coordinator.retry_marshal_paths", mErr)
	if len(pathsJSON) == 0 {
		pathsJSON = []byte("[]")
	}
	params.Paths = pathsJSON
	params.BaseRef = task.Branch
	params.StackBasePart, params.StackBaseBranch, params.StackBaseSha = "", "", ""
	if sb := schedule.StackBaseForPart(ctx, snap, task, part); sb != nil {
		params.StackBasePart, params.StackBaseBranch, params.StackBaseSha = sb.Part, sb.Branch, sb.SHA
		if sb.SHA != "" {
			params.BaseRef = sb.SHA
		} else if sb.Branch != "" {
			params.BaseRef = sb.Branch
		}
	}
	return params
}

func findRetryTaskPart(snap schedule.Snapshot, prev dbgen.CoordinatorDispatch) (schedule.Task, schedule.PartSpec, bool) {
	wantID := ""
	if prev.TaskID != nil {
		wantID = strings.TrimSpace(*prev.TaskID)
	}
	wantKey := strings.TrimSpace(prev.TaskKey)
	for _, t := range snap.Tasks {
		if (wantID != "" && t.ID == wantID) || (wantKey != "" && t.Key() == wantKey) {
			for _, p := range t.Parts {
				if p.Key == prev.PartKey {
					return t, p, true
				}
			}
		}
	}
	return schedule.Task{}, schedule.PartSpec{}, false
}

func (c *Engine) stopAll(ctx context.Context) (CoordinatorStatusResponse, error) {
	q := dbgen.New(c.app.DB)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	cur, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	if _, err := q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModePaused, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget,
		DefaultProfile: cur.DefaultProfile, PauseReason: "Аварийная остановка оператором",
	}); err != nil {
		return CoordinatorStatusResponse{}, err
	}
	active, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	sup := c.ResolveSupervisor()
	var finishErrs []error
	for _, row := range active {
		if row.Status == coordinator.DispatchPendingConfirm {
			continue
		}
		if sup != nil {
			pgops.LogNonFatalErrf(sup.StopDispatch(ctx, row.ID), "coordinator.stop_all.stop_dispatch(id=%d)", row.ID)
		}
		if _, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: row.ID, Status: coordinator.DispatchStopped, ErrorMessage: "Аварийная остановка оператором",
		}); err != nil {
			finishErrs = append(finishErrs, fmt.Errorf("dispatch #%d: %w", row.ID, err))
		}
	}
	if len(finishErrs) > 0 {
		return CoordinatorStatusResponse{}, fmt.Errorf("не удалось завершить запуски при аварийной остановке: %w", errors.Join(finishErrs...))
	}
	status, err := c.Status(ctx)
	if err != nil {
		return CoordinatorStatusResponse{}, err
	}
	c.app.PublishEvent(StreamEvent{Rev: status.Rev, Kind: "coordinator", Private: true})
	return status, nil
}

func (c *Engine) listRunners(ctx context.Context) (CoordinatorRunnersResponse, error) {
	q := dbgen.New(c.app.DB)
	pgops.LogNonFatalErr("coordinator.list_runners.ensure_settings", q.CoordinatorEnsureSettings(ctx))
	settings, sErr := q.CoordinatorGetSettings(ctx)
	pgops.LogNonFatalErr("coordinator.list_runners.get_settings", sErr)
	c.mu.RLock()
	cfg, look := c.runnersCfg, c.lookPath
	c.mu.RUnlock()
	if settings.DefaultProfile != "" {
		cfg.DefaultProfile = settings.DefaultProfile
	}
	projectDir := ""
	if r, ok := c.app.Repos[c.app.Project]; ok {
		projectDir = r.Path
	}
	return CoordinatorRunnersResponse{
		DefaultProfile: cfg.DefaultProfile,
		Runners:        coordinator.DetectRunners(cfg, look, projectDir),
	}, nil
}

func (c *Engine) saveRunners(ctx context.Context, cfg coordinator.RunnersConfig) (CoordinatorRunnersResponse, error) {
	if err := coordinator.ValidateRunnersConfig(cfg); err != nil {
		return CoordinatorRunnersResponse{}, deskkit.Problem(err.Error())
	}
	path := filepath.Join(c.ResolvedConfigDir(), coordinator.RunnersConfigFilename)
	if err := coordinator.SaveRunnersConfig(path, cfg); err != nil {
		return CoordinatorRunnersResponse{}, deskkit.Problem(err.Error())
	}
	c.mu.Lock()
	c.runnersCfg = cfg
	c.mu.Unlock()
	q := dbgen.New(c.app.DB)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return CoordinatorRunnersResponse{}, err
	}
	cur, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return CoordinatorRunnersResponse{}, err
	}
	if _, err := q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: cur.Mode, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget,
		DefaultProfile: strings.TrimSpace(cfg.DefaultProfile), PauseReason: cur.PauseReason, PausedByBreaker: cur.PausedByBreaker,
	}); err != nil {
		return CoordinatorRunnersResponse{}, err
	}
	rev, revErr := q.GetDeskRev(ctx)
	pgops.LogNonFatalErr("coordinator.save_runners.get_desk_rev", revErr)
	c.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return c.listRunners(ctx)
}

func (c *Engine) readDispatchLogs(ctx context.Context, id int64, tail int) (CoordinatorLogsResponse, error) {
	q := dbgen.New(c.app.DB)
	row, err := q.CoordinatorGetDispatchByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return CoordinatorLogsResponse{}, errDispatchNotFound
	}
	if err != nil {
		return CoordinatorLogsResponse{}, err
	}
	if tail <= 0 {
		tail = 120
	}
	var lines string
	if sup := c.ResolveSupervisor(); sup != nil {
		if out, err := sup.ReadLogTail(id, tail); err == nil {
			lines = out
		}
	}
	if lines == "" && row.LogPath != "" {
		if raw, err := os.ReadFile(row.LogPath); err == nil {
			all := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
			if len(all) > tail {
				all = all[len(all)-tail:]
			}
			lines = strings.Join(all, "\n")
		}
	}
	return CoordinatorLogsResponse{DispatchID: row.ID, Status: row.Status, LogPath: row.LogPath, Lines: lines}, nil
}
