package integrations

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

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
	op.MaxBodyBytes = deskkit.MaxAPIBodyBytes
	op.SkipValidateBody = true
	huma.Register(api, op, func(ctx context.Context, in *prPostInput[Req]) (*prOutput[Resp], error) {
		res, err := action(ctx, in.RawBody)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &prOutput[Resp]{Body: res}, nil
	})
}

func RegisterPRAPI(api huma.API, svc *PRService, remote PullRequests, publish func(context.Context, []byte) (PublishResponse, error)) {
	publishErrs := []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
	}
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
	}, func(ctx context.Context, in *PreviewInput) (*prOutput[PreviewResponse], error) {
		resp, err := svc.Preview(ctx, in)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &prOutput[PreviewResponse]{Body: resp}, nil
	})

	registerPRPost[PublishRequest](api, huma.Operation{
		OperationID: "post-pr-publish",
		Method:      http.MethodPost,
		Path:        "/api/pr/publish",
		Summary:     "Push branch to remote and record PR delivery with explicit A4 confirmation (operator-only)",
		Errors:      publishErrs,
	}, publish)

	registerPRPost[SyncRequest](api, huma.Operation{
		OperationID: "post-pr-sync",
		Method:      http.MethodPost,
		Path:        "/api/pr/sync",
		Summary:     "Check remote merge state for a published PR delivery (operator-only)",
		Errors:      publishErrs,
	}, svc.Sync)

	huma.Register(api, huma.Operation{
		OperationID: "get-pr-remote-status",
		Method:      http.MethodGet,
		Path:        "/api/pr/remote/status",
		Summary:     "Inspect remote pull request CI status and approvals via provider API (operator-only)",
		Errors:      remoteErrs,
	}, func(ctx context.Context, in *PrRemoteStatusInput) (*prOutput[PrRemoteStatusResponse], error) {
		resp, err := remote.Status(ctx, in)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &prOutput[PrRemoteStatusResponse]{Body: resp}, nil
	})

	registerPRPost[PrRemoteCreateRequest](api, huma.Operation{
		OperationID: "post-pr-remote-create",
		Method:      http.MethodPost,
		Path:        "/api/pr/remote/create",
		Summary:     "Create a pull request via remote provider API with A4 confirmation (operator-only)",
		Errors:      remoteErrs,
	}, remote.Create)

	registerPRPost[PrRemoteImportCommentsRequest](api, huma.Operation{
		OperationID: "post-pr-remote-import-comments",
		Method:      http.MethodPost,
		Path:        "/api/pr/remote/import-comments",
		Summary:     "Import and IFC-sanitize remote pull request review comments (operator-only)",
		Errors:      remoteErrs,
	}, remote.ImportComments)
}
