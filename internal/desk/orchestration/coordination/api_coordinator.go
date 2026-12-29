package coordination

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/coordinator"
	"vernier/internal/desk/deskkit"
)

const coordinatorDryRunWriteTimeout = 2 * time.Minute

// RunnerRemotePolicy carries remote runner binary restrictions and deadline extension for HTTP handlers.
type RunnerRemotePolicy struct {
	Remote              bool
	AllowedBinaries     []string
	ExtendWriteDeadline func(time.Duration) error
}

type runnerRemotePolicyCtxKey struct{}

// WithRunnerRemotePolicy attaches RunnerRemotePolicy to ctx.
func WithRunnerRemotePolicy(ctx context.Context, policy RunnerRemotePolicy) context.Context {
	return context.WithValue(ctx, runnerRemotePolicyCtxKey{}, policy)
}

func runnerRemotePolicyFromContext(ctx context.Context) RunnerRemotePolicy {
	if ctx == nil {
		return RunnerRemotePolicy{}
	}
	p, _ := ctx.Value(runnerRemotePolicyCtxKey{}).(RunnerRemotePolicy)
	return p
}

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
type coordinatorCleanupInput struct {
	DryRunQuery bool                       `query:"dry_run" required:"false" doc:"Preview cleanup targets without deleting files or draining pool slots"`
	Body        *CoordinatorCleanupRequest `required:"false"`
}
type coordinatorCleanupOutput struct{ Body CoordinatorCleanupResponse }

func (a *Services) RegisterCoordinatorAPI(api huma.API, _ string) {
	coord := a.CoordinatorEngine()
	coord.Start()

	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusInternalServerError}
	a.registerAttentionAPI(api)
	registerCoordinatorStatusRoutes(api, coord, errs)
	registerCoordinatorCleanupRoutes(api, coord, errs)
	registerCoordinatorDispatchRoutes(api, coord, errs)
	registerCoordinatorLiveDiff(api, coord)
	a.registerReviewSubthreadAPI(api)
	registerCoordinatorRunnerRoutes(api, coord, errs)
	a.registerCoordinatorChiefAPI(api, coord, errs)
	a.registerCoordinatorAutonomyAPI(api, errs)
	startCoordinatorDiskCleanupMonitor(coord)
}

func registerCoordinatorCleanupRoutes(api huma.API, coord *Engine, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID:      "post-coordinator-cleanup",
		Method:           http.MethodPost,
		Path:             "/api/coordinator/cleanup",
		Summary:          "Run or preview universal disk cleanup, orphan worktree pruning, and idle worktree pool draining (operator-admin only)",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *coordinatorCleanupInput) (*coordinatorCleanupOutput, error) {
		if policy := runnerRemotePolicyFromContext(ctx); policy.ExtendWriteDeadline != nil {
			_ = policy.ExtendWriteDeadline(coordinatorDryRunWriteTimeout + 15*time.Second)
		}
		sup, ok := coord.ResolveSupervisor().(*DeskCoordinatorSupervisor)
		if !ok || sup == nil {
			coord.EnsureDefaultSupervisor()
			sup, _ = coord.ResolveSupervisor().(*DeskCoordinatorSupervisor)
		}
		if sup == nil {
			return nil, huma.Error503ServiceUnavailable("супервизор координатора недоступен")
		}
		dryRun := in.DryRunQuery || (in.Body != nil && in.Body.DryRun)
		res, err := sup.RunDiskCleanup(ctx, CoordinatorCleanupRequest{DryRun: dryRun})
		return &coordinatorCleanupOutput{Body: res}, deskkit.MapAPIError(err)
	})
}

func startCoordinatorDiskCleanupMonitor(coord *Engine) {
	if coord == nil {
		return
	}
	if sup, ok := coord.ResolveSupervisor().(*DeskCoordinatorSupervisor); ok && sup != nil {
		sup.StartDiskCleanupMonitor(nil)
	}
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
		res, err := coord.UpdateMode(ctx, in.Body)
		return &coordinatorStatusOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-refresh", Method: http.MethodPost, Path: "/api/coordinator/refresh",
		Summary: "Re-evaluate the MWIS scheduler and refresh coordinator dispatch suggestions (operator-only)", Errors: errs,
	}, func(ctx context.Context, _ *struct{}) (*coordinatorStatusOutput, error) {
		res, err := coord.Refresh(ctx, "manual", 0)
		return &coordinatorStatusOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-stop-all", Method: http.MethodPost, Path: "/api/coordinator/stop-all",
		Summary: "Emergency stop: pause coordinator and stop all active dispatches (operator-only)", Errors: errs,
	}, func(ctx context.Context, _ *struct{}) (*coordinatorStatusOutput, error) {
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
		dispatches, err := coord.ApproveDispatches(ctx, in.Body.IDs, in.Body.ProfileID)
		return &coordinatorDispatchesOutput{Body: CoordinatorDispatchesResponse{Dispatches: dispatches}}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatches-skip", Method: http.MethodPost, Path: "/api/coordinator/dispatches/skip",
		Summary:      "Skip one or more suggested dispatches for the current plan version (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorSkipInput) (*coordinatorDispatchesOutput, error) {
		dispatches, err := coord.skipDispatches(ctx, in.Body.IDs)
		return &coordinatorDispatchesOutput{Body: CoordinatorDispatchesResponse{Dispatches: dispatches}}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatch-stop", Method: http.MethodPost, Path: "/api/coordinator/dispatches/{id}/stop",
		Summary: "Stop an active coordinator dispatch process group (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorDispatchIDInput) (*coordinatorDispatchOutput, error) {
		d, err := coord.stopDispatch(ctx, in.ID)
		return &coordinatorDispatchOutput{Body: d}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatch-retry", Method: http.MethodPost, Path: "/api/coordinator/dispatches/{id}/retry",
		Summary:      "Retry a failed, stopped, or stalled coordinator dispatch (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorRetryInput) (*coordinatorDispatchOutput, error) {
		d, err := coord.retryDispatch(ctx, in.ID, in.Body.ProfileID)
		return &coordinatorDispatchOutput{Body: d}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-dispatch-resume", Method: http.MethodPost, Path: "/api/coordinator/dispatches/{id}/resume",
		Summary:      "Resume a failed, stopped, or stalled coordinator dispatch in its preserved worktree (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorResumeInput) (*coordinatorDispatchOutput, error) {
		d, err := coord.resumeDispatch(ctx, in.ID, in.Body)
		return &coordinatorDispatchOutput{Body: d}, mapDispatchErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-dispatch-logs", Method: http.MethodGet, Path: "/api/coordinator/dispatches/{id}/logs",
		Summary: "Read the trailing log output of a coordinator dispatch (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorLogsInput) (*coordinatorLogsOutput, error) {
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
		res, err := coord.listRunners(ctx)
		return &coordinatorRunnersOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-coordinator-runners", Method: http.MethodPut, Path: "/api/coordinator/runners",
		Summary:      "Validate and atomically save runners.yaml with 0600 permissions (operator-only)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *coordinatorRunnersPutInput) (*coordinatorRunnersOutput, error) {
		if policy := runnerRemotePolicyFromContext(ctx); policy.Remote {
			if err := coordinator.ValidateRunnersConfigWithOptions(in.Body, coordinator.RunnersValidationOptions{
				RestrictBinaries: true,
				AllowedBinaries:  policy.AllowedBinaries,
			}); err != nil {
				return nil, huma.Error403Forbidden(err.Error())
			}
		}
		res, err := coord.saveRunners(ctx, in.Body)
		return &coordinatorRunnersOutput{Body: res}, deskkit.MapAPIError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-coordinator-runner-dry-run", Method: http.MethodPost, Path: "/api/coordinator/runners/{id}/dry-run",
		Summary: "Verify binary availability and version for a CLI agent profile without mutating state (operator-only)", Errors: errs,
	}, func(ctx context.Context, in *coordinatorDryRunInput) (*coordinatorDryRunOutput, error) {
		policy := runnerRemotePolicyFromContext(ctx)
		if policy.ExtendWriteDeadline != nil {
			_ = policy.ExtendWriteDeadline(coordinatorDryRunWriteTimeout)
		}
		coord.mu.RLock()
		cfg, look := coord.runnersCfg, coord.lookPath
		coord.mu.RUnlock()
		if policy.Remote {
			merged := coordinator.MergeProfiles(cfg)
			if prof, ok := merged[strings.TrimSpace(in.ID)]; ok {
				if err := coordinator.ValidateRunnerBinaryAllowlist(prof.Binary, policy.AllowedBinaries); err != nil {
					return nil, huma.Error403Forbidden(err.Error())
				}
			}
		}
		return &coordinatorDryRunOutput{Body: coordinator.DryRunProfile(ctx, in.ID, cfg, look)}, nil
	})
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
		res, err := eng.status(ctx)
		return &coordinatorAutonomyStatusOutput{Body: res}, mapAutonomyErr(err)
	})
	huma.Register(api, huma.Operation{OperationID: "put-coordinator-autonomy", Method: http.MethodPut, Path: "/api/coordinator/autonomy", Summary: "Update Control Level (a0/a1/a2/a4), audit_sample_pct, and merge_veto_seconds (operator-only)", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs}, func(ctx context.Context, in *coordinatorAutonomyUpdateInput) (*coordinatorAutonomyStatusOutput, error) {
		res, err := eng.updateSettings(ctx, in.Body)
		return &coordinatorAutonomyStatusOutput{Body: res}, mapAutonomyErr(err)
	})
	for _, op := range []struct {
		id, path, sum string
		undo          bool
	}{{"post-coordinator-autonomy-veto", "/api/coordinator/autonomy/veto", "Veto a pending A4 auto-merge before its veto window expires (operator-only)", false}, {"post-coordinator-autonomy-undo", "/api/coordinator/autonomy/undo", "Safely undo/revert a recently auto-merged local A4 commit (operator-only)", true}} {
		huma.Register(api, huma.Operation{OperationID: op.id, Method: http.MethodPost, Path: op.path, Summary: op.sum, MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs}, func(ctx context.Context, in *coordinatorAutonomyActionInput) (*coordinatorAutonomyEntryOutput, error) {
			res, err := eng.transitionA4(ctx, in.Body.ID, in.Body.Reason, op.undo)
			return &coordinatorAutonomyEntryOutput{Body: res}, mapAutonomyErr(err)
		})
	}
	registerCoordinatorAutonomyOverrideRoute(api, eng, errs)
}
