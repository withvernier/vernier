package coordination

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/deskkit"
)

const coordinatorOperatorOnlyMsg = "Управление встроенным координатором доступно только оператору."

type CoordinatorModeRequest = coordinator.ModeRequest
type CoordinatorApproveRequest = coordinator.ApproveRequest
type CoordinatorSkipRequest = coordinator.SkipRequest
type CoordinatorRetryRequest = coordinator.RetryRequest
type CoordinatorResumeRequest = coordinator.ResumeRequest
type CoordinatorDispatchesResponse = coordinator.DispatchesResponse
type CoordinatorRunnersResponse = coordinator.RunnersResponse
type CoordinatorLogsResponse = coordinator.LogsResponse

type coordinatorStatusOutput struct{ Body CoordinatorStatusResponse }
type coordinatorModeInput struct{ Body CoordinatorModeRequest }
type coordinatorApproveInput struct{ Body CoordinatorApproveRequest }
type coordinatorSkipInput struct{ Body CoordinatorSkipRequest }
type coordinatorDispatchesOutput struct{ Body CoordinatorDispatchesResponse }
type coordinatorDispatchOutput struct{ Body CoordinatorDispatch }
type coordinatorDispatchIDInput struct {
	ID int64 `path:"id" doc:"Coordinator dispatch identifier"`
}
type coordinatorRetryInput struct {
	ID   int64 `path:"id" doc:"Coordinator dispatch identifier"`
	Body CoordinatorRetryRequest
}
type coordinatorResumeInput struct {
	ID   int64 `path:"id" doc:"Coordinator dispatch identifier"`
	Body CoordinatorResumeRequest
}
type coordinatorRunnersOutput struct{ Body CoordinatorRunnersResponse }
type coordinatorRunnersPutInput struct{ Body coordinator.RunnersConfig }
type coordinatorDryRunInput struct {
	ID string `path:"id" doc:"CLI agent profile identifier"`
}
type coordinatorDryRunOutput struct{ Body coordinator.DryRunResult }
type coordinatorLogsInput struct {
	ID   int64 `path:"id" doc:"Coordinator dispatch identifier"`
	Tail int   `query:"tail" required:"false" doc:"Maximum trailing lines to return"`
}
type coordinatorLogsOutput struct{ Body CoordinatorLogsResponse }

func (a *Services) RegisterCoordinatorAPI(api huma.API, _ string) {
	coord := a.CoordinatorEngine()
	coord.Start()

	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusInternalServerError}
	registerCoordinatorStatusRoutes(api, coord, errs)
	registerCoordinatorDispatchRoutes(api, coord, errs)
	registerCoordinatorRunnerRoutes(api, coord, errs)
	a.registerCoordinatorChiefAPI(api, coord, errs)
	a.registerCoordinatorAutonomyAPI(api, errs)
}

func mapDispatchErr(err error) error {
	if errors.Is(err, errDispatchNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	return deskkit.MapAPIError(err)
}

func registerCoordinatorStatusRoutes(api huma.API, coord *Engine, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-status", Method: http.MethodGet, Path: "/api/coordinator/status",
		Summary: "Read built-in coordinator state, dispatch queue, waiting tasks, and detected runners (operator-only)",
		Errors:  []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*coordinatorStatusOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := coord.Status(ctx)
		return &coordinatorStatusOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-mode", Method: http.MethodPost, Path: "/api/coordinator/mode",
		Summary:          "Update coordinator mode (suggest/armed/paused), max_parallel, wave_budget, or default_profile (operator-only)",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *coordinatorModeInput) (*coordinatorStatusOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := coord.UpdateMode(ctx, in.Body)
		return &coordinatorStatusOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-refresh", Method: http.MethodPost, Path: "/api/coordinator/refresh",
		Summary: "Re-evaluate the MWIS scheduler and refresh coordinator dispatch suggestions (operator-only)", Errors: errs,
	}, func(ctx context.Context, _ *struct{}) (*coordinatorStatusOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := coord.Refresh(ctx, "manual", 0)
		return &coordinatorStatusOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-stop-all", Method: http.MethodPost, Path: "/api/coordinator/stop-all",
		Summary: "Emergency stop: pause coordinator and stop all active dispatches (operator-only)", Errors: errs,
	}, func(ctx context.Context, _ *struct{}) (*coordinatorStatusOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := coord.stopAll(ctx)
		return &coordinatorStatusOutput{Body: res}, deskkit.MapAPIError(err)
	})
}

func registerCoordinatorDispatchRoutes(api huma.API, coord *Engine, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatches-approve", Method: http.MethodPost, Path: "/api/coordinator/dispatches/approve",
		Summary:      "Confirm one or more suggested dispatches with the selected CLI agent profile (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorApproveInput) (*coordinatorDispatchesOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		dispatches, err := coord.ApproveDispatches(ctx, in.Body.IDs, in.Body.ProfileID)
		return &coordinatorDispatchesOutput{Body: CoordinatorDispatchesResponse{Dispatches: dispatches}}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatches-skip", Method: http.MethodPost, Path: "/api/coordinator/dispatches/skip",
		Summary:      "Skip one or more suggested dispatches for the current plan version (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorSkipInput) (*coordinatorDispatchesOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		dispatches, err := coord.skipDispatches(ctx, in.Body.IDs)
		return &coordinatorDispatchesOutput{Body: CoordinatorDispatchesResponse{Dispatches: dispatches}}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatch-stop", Method: http.MethodPost, Path: "/api/coordinator/dispatches/{id}/stop",
		Summary: "Stop an active coordinator dispatch process group (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorDispatchIDInput) (*coordinatorDispatchOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		d, err := coord.stopDispatch(ctx, in.ID)
		return &coordinatorDispatchOutput{Body: d}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatch-retry", Method: http.MethodPost, Path: "/api/coordinator/dispatches/{id}/retry",
		Summary:      "Retry a failed, stopped, or stalled coordinator dispatch (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorRetryInput) (*coordinatorDispatchOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		d, err := coord.retryDispatch(ctx, in.ID, in.Body.ProfileID)
		return &coordinatorDispatchOutput{Body: d}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatch-resume", Method: http.MethodPost, Path: "/api/coordinator/dispatches/{id}/resume",
		Summary:      "Resume a failed, stopped, or stalled coordinator dispatch in its preserved worktree (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorResumeInput) (*coordinatorDispatchOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		d, err := coord.resumeDispatch(ctx, in.ID, in.Body)
		return &coordinatorDispatchOutput{Body: d}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-dispatch-logs", Method: http.MethodGet, Path: "/api/coordinator/dispatches/{id}/logs",
		Summary: "Read the trailing log output of a coordinator dispatch (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorLogsInput) (*coordinatorLogsOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := coord.readDispatchLogs(ctx, in.ID, in.Tail)
		return &coordinatorLogsOutput{Body: res}, mapDispatchErr(err)
	})
}

func registerCoordinatorRunnerRoutes(api huma.API, coord *Engine, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-runners", Method: http.MethodGet, Path: "/api/coordinator/runners",
		Summary: "List detected CLI agent profiles, hook readiness, and default selection (operator-only)",
		Errors:  []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*coordinatorRunnersOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := coord.listRunners(ctx)
		return &coordinatorRunnersOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-coordinator-runners", Method: http.MethodPut, Path: "/api/coordinator/runners",
		Summary:      "Validate and atomically save runners.yaml with 0600 permissions (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorRunnersPutInput) (*coordinatorRunnersOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := coord.saveRunners(ctx, in.Body)
		return &coordinatorRunnersOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-runner-dry-run", Method: http.MethodPost, Path: "/api/coordinator/runners/{id}/dry-run",
		Summary: "Verify binary availability and version for a CLI agent profile without mutating state (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorDryRunInput) (*coordinatorDryRunOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		coord.mu.RLock()
		cfg, look := coord.runnersCfg, coord.lookPath
		coord.mu.RUnlock()
		return &coordinatorDryRunOutput{Body: coordinator.DryRunProfile(ctx, in.ID, cfg, look)}, nil
	})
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
		accepted := err == nil && dispatcher.StartViaSupervisor(ctx, q, sup, row, profile, true)
		out = append(out, dispatcher.Outcome(ctx, q, row, accepted))
	}
	rev, _ := q.GetDeskRev(ctx)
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
	rev, _ := q.GetDeskRev(ctx)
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
		_ = sup.StopDispatch(ctx, id)
	}
	finished, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
		ID: id, Status: coordinator.DispatchStopped, ExitCode: row.ExitCode, ErrorMessage: "Остановлено оператором",
	})
	if err != nil {
		return CoordinatorDispatch{}, err
	}
	rev, _ := q.GetDeskRev(ctx)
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
			_ = sup.StopDispatch(ctx, id)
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
	created, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
		TaskID: prev.TaskID, TaskKey: prev.TaskKey, TaskTitle: prev.TaskTitle, PartKey: prev.PartKey,
		PlanVersion: prev.PlanVersion, Repo: prev.Repo, Priority: prev.Priority, ProfileID: resolvedID,
		Holder: coord.Holder(resolvedID, prev.TaskKey, prev.PartKey), BaseRef: prev.BaseRef,
		StackBasePart: prev.StackBasePart, StackBaseBranch: prev.StackBaseBranch, StackBaseSha: prev.StackBaseSha,
		TriggerEvent: "retry", TriggerRev: prev.TriggerRev, Paths: prev.Paths,
	})
	if err != nil {
		return CoordinatorDispatch{}, err
	}
	if !c.Dispatcher().StartViaSupervisor(ctx, q, sup, created, profile, true) {
		created, _ = q.CoordinatorGetDispatchByID(ctx, created.ID)
	}
	rev, _ := q.GetDeskRev(ctx)
	c.app.PublishEvent(StreamEvent{Rev: rev, Kind: "coordinator", Private: true})
	return MapDispatchRow(created), nil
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
	for _, row := range active {
		if row.Status == coordinator.DispatchPendingConfirm {
			continue
		}
		if sup != nil {
			_ = sup.StopDispatch(ctx, row.ID)
		}
		_, _ = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: row.ID, Status: coordinator.DispatchStopped, ErrorMessage: "Аварийная остановка оператором",
		})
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
	_ = q.CoordinatorEnsureSettings(ctx)
	settings, _ := q.CoordinatorGetSettings(ctx)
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
	if err := q.CoordinatorEnsureSettings(ctx); err == nil {
		if cur, err := q.CoordinatorGetSettings(ctx); err == nil {
			_, _ = q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
				Mode: cur.Mode, MaxParallel: cur.MaxParallel, WaveBudget: cur.WaveBudget,
				DefaultProfile: strings.TrimSpace(cfg.DefaultProfile), PauseReason: cur.PauseReason, PausedByBreaker: cur.PausedByBreaker,
			})
		}
	}
	rev, _ := q.GetDeskRev(ctx)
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

type coordinatorAutonomyStatusOutput struct {
	Body CoordinatorAutonomyStatusResponse
}
type coordinatorAutonomyUpdateInput struct {
	Body CoordinatorAutonomyUpdateRequest
}
type coordinatorAutonomyActionInput struct {
	Body CoordinatorAutonomyActionRequest
}
type coordinatorAutonomyEntryOutput struct{ Body AutonomyAuditEntry }

func (a *Services) registerCoordinatorAutonomyAPI(api huma.API, errs []int) {
	eng := a.AutonomyEngine()
	patchCoordinatorOpenAPI(api)
	huma.Register(api, huma.Operation{OperationID: "get-coordinator-autonomy", Method: http.MethodGet, Path: "/api/coordinator/autonomy", Summary: "Read Control Level settings, calibration stats, pending A4 vetoes, recent auto-merges, and audit log (operator-only)", Errors: []int{http.StatusForbidden, http.StatusInternalServerError}}, func(ctx context.Context, _ *struct{}) (*coordinatorAutonomyStatusOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := eng.status(ctx)
		return &coordinatorAutonomyStatusOutput{Body: res}, mapAutonomyErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "put-coordinator-autonomy", Method: http.MethodPut, Path: "/api/coordinator/autonomy", Summary: "Update Control Level (a0/a1/a2/a4), audit_sample_pct, and merge_veto_seconds (operator-only)", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs}, func(ctx context.Context, in *coordinatorAutonomyUpdateInput) (*coordinatorAutonomyStatusOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
		}
		res, err := eng.updateSettings(ctx, in.Body)
		return &coordinatorAutonomyStatusOutput{Body: res}, mapAutonomyErr(err)
	})
	for _, op := range []struct {
		id, path, sum string
		undo          bool
	}{{"post-coordinator-autonomy-veto", "/api/coordinator/autonomy/veto", "Veto a pending A4 auto-merge before its veto window expires (operator-only)", false}, {"post-coordinator-autonomy-undo", "/api/coordinator/autonomy/undo", "Safely undo/revert a recently auto-merged local A4 commit (operator-only)", true}} {
		huma.Register(api, huma.Operation{OperationID: op.id, Method: http.MethodPost, Path: op.path, Summary: op.sum, MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs}, func(ctx context.Context, in *coordinatorAutonomyActionInput) (*coordinatorAutonomyEntryOutput, error) {
			if !deskkit.PrincipalFromContext(ctx).IsOperator() {
				return nil, huma.Error403Forbidden(coordinatorOperatorOnlyMsg)
			}
			res, err := eng.transitionA4(ctx, in.Body.ID, in.Body.Reason, op.undo)
			return &coordinatorAutonomyEntryOutput{Body: res}, mapAutonomyErr(err)
		})
	}
	registerCoordinatorAutonomyOverrideRoute(api, eng, errs)
}
