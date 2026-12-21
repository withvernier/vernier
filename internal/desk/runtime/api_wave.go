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
	Rev             int64            `json:"rev"`
	WaveID          string           `json:"wave_id"`
	ParentRunID     int64            `json:"parent_run_id"`
	TaskID          string           `json:"task_id"`
	TaskKey         string           `json:"task_key"`
	Part            string           `json:"part"`
	ConventionBlock string           `json:"convention_block,omitempty"`
	Workers         []WaveWorkerInfo `json:"workers"`
}

// WaveService spawns isolated worker waves and reads wave statuses.
type WaveService interface {
	WaveSpawn(context.Context, WaveSpawnRequest) (WaveSpawnResponse, error)
	WaveStatus(context.Context, string) (WaveStatusResponse, error)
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

type wavePlanInput struct {
	Body WavePlanRequest
}

type wavePlanOutput struct {
	Body WavePlanResponse
}

func RegisterWaveAPI(api huma.API, service WaveService) {
	huma.Register(api, huma.Operation{
		OperationID:      "post-wave-plan",
		Method:           http.MethodPost,
		Path:             "/api/waves/plan",
		Summary:          "Preview wave DAG layers, path overlaps, and Shared Convention Block without mutating state",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(_ context.Context, in *wavePlanInput) (*wavePlanOutput, error) {
		resp, err := PlanWave(in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &wavePlanOutput{Body: resp}, nil
	})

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
		resp, err := service.WaveSpawn(ctx, in.Body)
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
		resp, err := service.WaveStatus(ctx, strings.TrimSpace(in.WaveID))
		if errors.Is(err, ErrWaveNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &waveStatusOutput{Body: resp}, nil
	})
}
