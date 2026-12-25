package coordination

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

type liveDiffInput struct {
	ID       int64  `path:"id" doc:"Coordinator dispatch identifier"`
	SinceSHA string `query:"since_sha" doc:"diff_sha returned by a previous snapshot"`
}

type liveDiffOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         liveDiffResponse
}

func registerCoordinatorLiveDiff(api huma.API, c *Engine) {
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-dispatch-live-diff",
		Method:      http.MethodGet,
		Path:        "/api/coordinator/dispatches/{id}/live-diff",
		Summary:     "Read the current sanitized worktree diff for a coordinator dispatch (operator-only)",
		Errors:      []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, in *liveDiffInput) (*liveDiffOutput, error) {
		res, err := c.readDispatchLiveDiff(ctx, in.ID, in.SinceSHA)
		if err != nil {
			return nil, mapDispatchErr(err)
		}
		return &liveDiffOutput{CacheControl: "no-store", Body: res}, nil
	})
}
