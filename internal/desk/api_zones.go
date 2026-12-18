package desk

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

type blobCreateInput struct {
	Body blobCreateRequest
}

type blobCreateOutput struct {
	Body blobCreateResponse
}

type blobGetInput struct {
	SHA256 string `path:"sha256"`
}

type blobGetOutput struct {
	Body blobGetResponse
}

type contextZoneUpsertInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  contextZoneUpsertRequest
}

type contextZoneUpsertOutput struct {
	Body contextZoneRecord
}

type contextZonesListInput struct {
	Actor string `header:"X-VRN-Actor"`
	Zone  string `query:"zone"`
}

type contextZonesListOutput struct {
	Body contextZonesListResponse
}

type telemetryCreateInput struct {
	Body telemetryCreateRequest
}

type telemetryCreateOutput struct {
	Body telemetryRecord
}

type telemetryListInput struct {
	TaskID string `query:"task_id"`
	RunID  int64  `query:"run_id"`
}

type telemetryListOutput struct {
	Body telemetryListResponse
}

type daySummaryOutput struct {
	Body daySummaryResponse
}

func (a *App) registerZonesAPI(api huma.API) {
	a.registerBlobAndZoneAPI(api)
	a.registerTelemetryAndDayAPI(api)
}

func (a *App) registerBlobAndZoneAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-blob",
		Method:       http.MethodPost,
		Path:         "/api/blobs",
		Summary:      "Store a content-addressed blob deduplicated by SHA-256",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *blobCreateInput) (*blobCreateOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() {
			if err := a.checkAnyActiveRunTaint(ctx, "blobs"); err != nil {
				return nil, mapAPIError(err)
			}
		}
		resp, err := a.putBlobForPrincipal(ctx, in.Body, p)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &blobCreateOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-blob",
		Method:      http.MethodGet,
		Path:        "/api/blobs/{sha256}",
		Summary:     "Read and verify a content-addressed blob by SHA-256",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *blobGetInput) (*blobGetOutput, error) {
		p := principalFromContext(ctx)
		resp, code, err := a.getBlobForPrincipal(ctx, in.SHA256, p)
		if err != nil {
			if code == http.StatusForbidden {
				return nil, huma.Error403Forbidden(err.Error())
			}
			if code == http.StatusNotFound {
				return nil, huma.Error404NotFound(err.Error())
			}
			return nil, mapAPIError(err)
		}
		return &blobGetOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-context-zone",
		Method:       http.MethodPost,
		Path:         "/api/zones",
		Summary:      "Upsert a context record into confirmed, private, or derived zone",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *contextZoneUpsertInput) (*contextZoneUpsertOutput, error) {
		p := principalFromContext(ctx)
		zone := strings.ToLower(strings.TrimSpace(in.Body.Zone))
		if !p.IsOperator() {
			if zone == ZoneConfirmed {
				return nil, huma.Error403Forbidden("Подтверждение записей в зоне confirmed доступно только разработчику.")
			}
			if zone == ZonePrivate {
				return nil, huma.Error403Forbidden("Запись в приватную зону контекста запрещена для агента.")
			}
			if err := a.checkAnyActiveRunTaint(ctx, "zones"); err != nil {
				return nil, mapAPIError(err)
			}
		}
		resp, err := a.upsertContextZoneForPrincipal(ctx, in.Body, p)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &contextZoneUpsertOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-context-zones",
		Method:      http.MethodGet,
		Path:        "/api/zones",
		Summary:     "List context zone records optionally filtered by zone",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *contextZonesListInput) (*contextZonesListOutput, error) {
		p := principalFromContext(ctx)
		agent := !p.IsOperator()
		if agent && strings.EqualFold(strings.TrimSpace(in.Zone), ZonePrivate) {
			return nil, huma.Error403Forbidden("Доступ к приватной зоне контекста запрещён для агента.")
		}
		resp, err := a.listContextZones(ctx, in.Zone, agent)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &contextZonesListOutput{Body: resp}, nil
	})
}

func (a *App) registerTelemetryAndDayAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-telemetry",
		Method:       http.MethodPost,
		Path:         "/api/telemetry",
		Summary:      "Record run resource telemetry (tokens, duration_ms, cost_usd)",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *telemetryCreateInput) (*telemetryCreateOutput, error) {
		resp, err := a.recordTelemetry(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &telemetryCreateOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-telemetry",
		Method:      http.MethodGet,
		Path:        "/api/telemetry",
		Summary:     "Query run resource telemetry and aggregates by task_id or run_id",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *telemetryListInput) (*telemetryListOutput, error) {
		resp, err := a.listTelemetry(ctx, in.TaskID, in.RunID)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &telemetryListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-day-summary",
		Method:      http.MethodGet,
		Path:        "/api/day",
		Summary:     "Read Day Mode summary (L1-L3 priorities, active runs with telemetry, merges, zones)",
		Errors: []int{
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, _ *struct{}) (*daySummaryOutput, error) {
		resp, err := a.buildDaySummary(ctx)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &daySummaryOutput{Body: resp}, nil
	})
}
