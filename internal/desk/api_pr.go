package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/integrations"
)

type prPreviewInput struct {
	Repo   string `query:"repo" required:"false" doc:"Optional repository key"`
	Task   string `query:"task" required:"false" doc:"Optional task key (e.g. VRN-441)"`
	Source string `query:"source" required:"false" doc:"Source branch name"`
	Target string `query:"target" required:"false" doc:"Target branch name"`
	Mode   string `query:"mode" required:"false" doc:"PR mode: task or branch"`
}

type prOutput[T any] struct {
	Body T
}

// Huma needs Body to document the schema. Pass the original bytes to the
// operation so its strict decoder can still reject unknown fields.
type prPostInput[T any] struct {
	RawBody []byte
	Body    T
}

func registerPRPost[Req, Resp any](api huma.API, op huma.Operation, action func(context.Context, []byte) (Resp, error)) {
	op.MaxBodyBytes = maxAPIBodyBytes
	op.SkipValidateBody = true
	huma.Register(api, op, func(ctx context.Context, in *prPostInput[Req]) (*prOutput[Resp], error) {
		res, err := action(ctx, in.RawBody)
		if err != nil {
			return nil, err
		}
		return &prOutput[Resp]{Body: res}, nil
	})
}

func (a *App) registerPRAPI(api huma.API) {
	publishErrs := []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
	}
	remote := integrations.PullRequests{Connect: a.buildPRProviderClient}
	remoteErrs := []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusPreconditionFailed,
		http.StatusInternalServerError,
		http.StatusBadGateway,
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-pr-preview",
		Method:      http.MethodGet,
		Path:        "/api/pr/preview",
		Summary:     "Build PR preview metadata, commits, files, checks, and linked delivery (operator-only)",
		Errors:      publishErrs,
	}, func(ctx context.Context, in *prPreviewInput) (*prOutput[prPreviewResponse], error) {
		resp, err := a.prPreview(ctx, in)
		if err != nil {
			return nil, err
		}
		return &prOutput[prPreviewResponse]{Body: resp}, nil
	})

	registerPRPost[prPublishRequest](api, huma.Operation{
		OperationID: "post-pr-publish",
		Method:      http.MethodPost,
		Path:        "/api/pr/publish",
		Summary:     "Push branch to remote and record PR delivery with explicit A4 confirmation (operator-only)",
		Errors:      publishErrs,
	}, a.prPublish)

	registerPRPost[prSyncRequest](api, huma.Operation{
		OperationID: "post-pr-sync",
		Method:      http.MethodPost,
		Path:        "/api/pr/sync",
		Summary:     "Check remote merge state for a published PR delivery (operator-only)",
		Errors:      publishErrs,
	}, a.prSync)

	huma.Register(api, huma.Operation{
		OperationID: "get-pr-remote-status",
		Method:      http.MethodGet,
		Path:        "/api/pr/remote/status",
		Summary:     "Inspect remote pull request CI status and approvals via provider API (operator-only)",
		Errors:      remoteErrs,
	}, func(ctx context.Context, in *integrations.PrRemoteStatusInput) (*prOutput[integrations.PrRemoteStatusResponse], error) {
		resp, err := remote.Status(ctx, in)
		if err != nil {
			return nil, err
		}
		return &prOutput[integrations.PrRemoteStatusResponse]{Body: resp}, nil
	})

	registerPRPost[integrations.PrRemoteCreateRequest](api, huma.Operation{
		OperationID: "post-pr-remote-create",
		Method:      http.MethodPost,
		Path:        "/api/pr/remote/create",
		Summary:     "Create a pull request via remote provider API with A4 confirmation (operator-only)",
		Errors:      remoteErrs,
	}, remote.Create)

	registerPRPost[integrations.PrRemoteImportCommentsRequest](api, huma.Operation{
		OperationID: "post-pr-remote-import-comments",
		Method:      http.MethodPost,
		Path:        "/api/pr/remote/import-comments",
		Summary:     "Import and IFC-sanitize remote pull request review comments (operator-only)",
		Errors:      remoteErrs,
	}, remote.ImportComments)
}
