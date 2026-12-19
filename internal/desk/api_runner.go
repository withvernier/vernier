package desk

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

func runnerShortSuffix() string { return deskruntime.RunnerShortSuffix() }
func runnerGitEnv() []string    { return deskruntime.RunnerGitEnv() }
func (a *App) resolveRunnerTask(ctx context.Context, rawTask string) (taskID, taskKey string, err error) {
	q := dbgen.New(a.db)
	trimmed := strings.TrimSpace(rawTask)
	if trimmed == "" {
		return "", "", problem("Укажите задачу (task)")
	}
	if uuidPattern.MatchString(trimmed) {
		numPtr, numErr := q.PairGetTaskNumber(ctx, trimmed)
		if errors.Is(numErr, pgx.ErrNoRows) {
			return "", "", problem("Задача не найдена")
		}
		if numErr != nil {
			return "", "", numErr
		}
		return trimmed, fmt.Sprintf("VRN-%d", runTaskNumber(numPtr)), nil
	}
	upper := strings.ToUpper(trimmed)
	if !depTaskPattern.MatchString(upper) {
		return "", "", problem("Некорректный идентификатор задачи (ожидается VRN-N или UUID)")
	}
	num, convErr := strconv.Atoi(strings.TrimPrefix(upper, "VRN-"))
	if convErr != nil || num <= 0 {
		return "", "", problem("Некорректный номер задачи")
	}
	n32 := int32(num)
	row, rowErr := q.WorkGetTaskForCloseByNumber(ctx, &n32)
	if errors.Is(rowErr, pgx.ErrNoRows) {
		return "", "", problem("Задача не найдена")
	}
	if rowErr != nil {
		return "", "", rowErr
	}
	return row.ID, fmt.Sprintf("VRN-%d", num), nil
}

func createRunnerWorktree(ctx context.Context, repo gitcheck.Repository, taskKey, part, preset string) (string, string, string, error) {
	return deskruntime.CreateRunnerWorktree(ctx, repo, taskKey, part, preset)
}
func pathsTouchWebUI(paths []string) bool { return deskruntime.PathsTouchWebUI(paths) }
func provisionWorktreeNodeModules(ctx context.Context, repoPath, wtPath string) {
	deskruntime.ProvisionWorktreeNodeModules(ctx, repoPath, wtPath)
}
func cleanupRunnerWorktree(repoPath, wtPath, branch string) {
	deskruntime.CleanupRunnerWorktree(repoPath, wtPath, branch)
}

// RunnerPresetInfo preserves the Desk API for available runner presets.
type RunnerPresetInfo = deskruntime.RunnerPresetInfo

// RunnerSession is the public snapshot of a Desk-launched process.
type RunnerSession = deskruntime.RunnerSession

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

func (a *App) registerRunnerAPI(api huma.API, host string) {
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
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Управление запусками CLI-агентов доступно только оператору.")
		}
		return &runnersListOutput{Body: a.runnerManager().list(in.Task, in.Part)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-runner-launch",
		Method:           http.MethodPost,
		Path:             "/api/runners/launch",
		Summary:          "Launch an allowlisted CLI agent inside a dedicated worktree and registered work_run (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *runnerLaunchInput) (*runnerSessionOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Запуск CLI-агентов из Desk доступен только оператору.")
		}
		sess, err := a.launchRunner(ctx, host, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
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
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Остановка CLI-агентов из Desk доступна только оператору.")
		}
		sess, err := a.stopRunner(ctx, in.ID)
		if errors.Is(err, deskruntime.ErrRunnerNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &runnerSessionOutput{Body: sess}, nil
	})
}
