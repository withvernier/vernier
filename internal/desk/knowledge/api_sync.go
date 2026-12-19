package knowledge

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

type syncSnapshotInput struct {
	Actor string `header:"X-VRN-Actor"`
}

type syncSnapshotOutput struct {
	Body SyncSnapshotResponse
}

func RegisterSyncAPI(api huma.API, snapshot func(context.Context) (SyncSnapshotResponse, error)) {
	huma.Register(api, huma.Operation{
		OperationID: "get-sync-snapshot",
		Method:      http.MethodGet,
		Path:        "/api/sync/snapshot",
		Summary:     "Export deterministic Team Hub sync snapshot containing strictly the confirmed zone",
		Errors: []int{
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, _ *syncSnapshotInput) (*syncSnapshotOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Экспорт снимка Team Hub доступен только оператору.")
		}
		resp, err := snapshot(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &syncSnapshotOutput{Body: resp}, nil
	})
}
