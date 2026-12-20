package runtime

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

// RunnersListResponse is returned by GET /api/runners.
type RunnersListResponse struct {
	Presets []RunnerPresetInfo `json:"presets"`
	Runners []RunnerSession    `json:"runners"`
}

// RunnerLaunchRequest is the JSON payload for POST /api/runners/launch.
type RunnerLaunchRequest struct {
	Task   string `json:"task"`
	Part   string `json:"part"`
	Preset string `json:"preset"`
	Holder string `json:"holder,omitempty"`
	Prompt string `json:"prompt,omitempty"`
	Rev    int64  `json:"rev,omitempty"`
}

// RunnerService exposes preset listing and runner session lifecycle to the HTTP layer.
type RunnerService interface {
	List(taskFilter, partFilter string) RunnersListResponse
	Launch(ctx context.Context, host string, req RunnerLaunchRequest) (RunnerSession, error)
	Stop(ctx context.Context, runnerID string) (RunnerSession, error)
}

type runnersListInput struct {
	Task string `query:"task" required:"false" doc:"Optional filter by task UUID or VRN-N key"`
	Part string `query:"part" required:"false" doc:"Optional filter by plan part key (e.g. R1, R2)"`
}

type runnersListOutput struct {
	Body RunnersListResponse
}

type runnerLaunchInput struct {
	Body RunnerLaunchRequest
}

type runnerSessionOutput struct {
	Body RunnerSession
}

type runnerStopInput struct {
	ID string `path:"id" doc:"Runner session identifier"`
}

func RegisterRunnerAPI(api huma.API, service RunnerService, host string) {
	errs := []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusConflict,
		http.StatusInternalServerError,
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-runners",
		Method:      http.MethodGet,
		Path:        "/api/runners",
		Summary:     "List CLI agent presets and active/recent Desk runner sessions (operator-only)",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, in *runnersListInput) (*runnersListOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Управление запусками CLI-агентов доступно только оператору.")
		}
		return &runnersListOutput{Body: service.List(in.Task, in.Part)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-runner-launch",
		Method:           http.MethodPost,
		Path:             "/api/runners/launch",
		Summary:          "Launch an allowlisted CLI agent inside a dedicated worktree and registered work_run (operator-only)",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *runnerLaunchInput) (*runnerSessionOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Запуск CLI-агентов из Desk доступен только оператору.")
		}
		sess, err := service.Launch(ctx, host, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &runnerSessionOutput{Body: sess}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-runner-stop",
		Method:      http.MethodPost,
		Path:        "/api/runners/{id}/stop",
		Summary:     "Stop a running CLI agent process group and release its work_run (operator-only)",
		Errors:      errs,
	}, func(ctx context.Context, in *runnerStopInput) (*runnerSessionOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Остановка CLI-агентов из Desk доступна только оператору.")
		}
		sess, err := service.Stop(ctx, in.ID)
		if errors.Is(err, ErrRunnerNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &runnerSessionOutput{Body: sess}, nil
	})
}
