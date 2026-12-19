package runtime

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

type WaveSpawnRequest struct {
	ParentRunID int64            `json:"parent_run_id"`
	Workers     []WaveWorkerSpec `json:"workers"`
}

type WaveSpawnResponse struct {
	Rev         int64            `json:"rev"`
	WaveID      string           `json:"wave_id"`
	ParentRunID int64            `json:"parent_run_id"`
	TaskID      string           `json:"task_id"`
	TaskKey     string           `json:"task_key"`
	Part        string           `json:"part"`
	Workers     []WaveWorkerInfo `json:"workers"`
}

type WaveHandlers struct {
	Spawn  func(context.Context, WaveSpawnRequest) (WaveSpawnResponse, error)
	Status func(context.Context, string) (WaveStatusResponse, error)
}

type waveSpawnInput struct {
	Body WaveSpawnRequest
}

type waveSpawnOutput struct {
	Body WaveSpawnResponse
}

type waveStatusInput struct {
	WaveID string `path:"wave_id"`
}

type waveStatusOutput struct {
	Body WaveStatusResponse
}

func RegisterWaveAPI(api huma.API, service WaveHandlers) {
	huma.Register(api, huma.Operation{
		OperationID:      "post-wave-spawn",
		Method:           http.MethodPost,
		Path:             "/api/waves/spawn",
		Summary:          "Spawn a wave of isolated child worker runs with monotonic scope narrowing",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *waveSpawnInput) (*waveSpawnOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Доступ к запуску волн запрещён.")
		}
		resp, err := service.Spawn(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &waveSpawnOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-wave-status",
		Method:      http.MethodGet,
		Path:        "/api/waves/{wave_id}",
		Summary:     "Read wave worker statuses and lineage-scoped taint summary",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *waveStatusInput) (*waveStatusOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Доступ к статусу волны запрещён.")
		}
		resp, err := service.Status(ctx, strings.TrimSpace(in.WaveID))
		if errors.Is(err, ErrWaveNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &waveStatusOutput{Body: resp}, nil
	})
}
