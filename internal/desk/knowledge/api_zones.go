package knowledge

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

type blobCreateInput struct {
	Body BlobCreateRequest
}

type blobCreateOutput struct {
	Body BlobCreateResponse
}

type blobGetInput struct {
	SHA256 string `path:"sha256"`
}

type blobGetOutput struct {
	Body BlobGetResponse
}

type contextZoneUpsertInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  ContextZoneUpsertRequest
}

type contextZoneUpsertOutput struct {
	Body ContextZoneRecord
}

type contextZonesListInput struct {
	Actor string `header:"X-VRN-Actor"`
	Zone  string `query:"zone"`
}

type contextZonesListOutput struct {
	Body ContextZonesListResponse
}

type telemetryCreateInput struct {
	Body TelemetryCreateRequest
}

type telemetryCreateOutput struct {
	Body TelemetryRecord
}

type telemetryListInput struct {
	TaskID string `query:"task_id"`
	RunID  int64  `query:"run_id"`
}

type telemetryListOutput struct {
	Body TelemetryListResponse
}

func RegisterZonesAPI(api huma.API, zones func() *Zones, checkTaint func(context.Context, string) error) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-blob",
		Method:       http.MethodPost,
		Path:         "/api/blobs",
		Summary:      "Store a content-addressed blob deduplicated by SHA-256",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *blobCreateInput) (*blobCreateOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() {
			if err := checkTaint(ctx, "blobs"); err != nil {
				return nil, deskkit.MapAPIError(err)
			}
		}
		resp, err := zones().PutBlobForPrincipal(ctx, in.Body, p)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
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
		p := deskkit.PrincipalFromContext(ctx)
		resp, code, err := zones().GetBlobForPrincipal(ctx, in.SHA256, p)
		if err != nil {
			if code == http.StatusForbidden {
				return nil, huma.Error403Forbidden(err.Error())
			}
			if code == http.StatusNotFound {
				return nil, huma.Error404NotFound(err.Error())
			}
			return nil, deskkit.MapAPIError(err)
		}
		return &blobGetOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-context-zone",
		Method:       http.MethodPost,
		Path:         "/api/zones",
		Summary:      "Upsert a context record into confirmed, private, or derived zone",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *contextZoneUpsertInput) (*contextZoneUpsertOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		zone := strings.ToLower(strings.TrimSpace(in.Body.Zone))
		if !p.CanReviewOrMerge() {
			if zone == ZoneConfirmed {
				return nil, huma.Error403Forbidden("Подтверждение записей в зоне confirmed доступно только разработчику.")
			}
			if zone == ZonePrivate {
				return nil, huma.Error403Forbidden("Запись в приватную зону контекста запрещена.")
			}
		}
		if !p.IsOperator() {
			if err := checkTaint(ctx, "zones"); err != nil {
				return nil, deskkit.MapAPIError(err)
			}
		}
		resp, err := zones().UpsertContextZoneForPrincipal(ctx, in.Body, p)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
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
		p := deskkit.PrincipalFromContext(ctx)
		excludePrivate := !p.CanReviewOrMerge()
		if excludePrivate && strings.EqualFold(strings.TrimSpace(in.Zone), ZonePrivate) {
			return nil, huma.Error403Forbidden("Доступ к приватной зоне контекста запрещён.")
		}
		resp, err := zones().ListContextZones(ctx, in.Zone, excludePrivate)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &contextZonesListOutput{Body: resp}, nil
	})
}

func RegisterTelemetryAPI(api huma.API, zones func() *Zones) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-telemetry",
		Method:       http.MethodPost,
		Path:         "/api/telemetry",
		Summary:      "Record run resource telemetry (tokens, thinking_tokens, duration_ms, cost_usd, actor_kind, telemetry_status, ledger)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *telemetryCreateInput) (*telemetryCreateOutput, error) {
		resp, err := zones().RecordTelemetry(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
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
		resp, err := zones().ListTelemetry(ctx, in.TaskID, in.RunID)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &telemetryListOutput{Body: resp}, nil
	})

}
