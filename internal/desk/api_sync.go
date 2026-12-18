package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

type syncSnapshotInput struct {
	Actor string `header:"X-VRN-Actor"`
}

type syncSnapshotOutput struct {
	Body syncSnapshotResponse
}

func (a *App) registerSyncAPI(api huma.API) {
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
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Экспорт снимка Team Hub доступен только оператору.")
		}
		resp, err := a.buildSyncSnapshot(ctx)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &syncSnapshotOutput{Body: resp}, nil
	})
}
