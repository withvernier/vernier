package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/gitcheck"
)

type prPreviewInput struct {
	Repo   string `query:"repo" required:"false" doc:"Optional repository key"`
	Task   string `query:"task" required:"false" doc:"Optional task key (e.g. VRN-441)"`
	Source string `query:"source" required:"false" doc:"Source branch name"`
	Target string `query:"target" required:"false" doc:"Target branch name"`
	Mode   string `query:"mode" required:"false" doc:"PR mode: task or branch"`
}

type prPreviewOutput struct {
	Body prPreviewResponse
}

type prPublishInput struct {
	RawBody []byte
	Body    prPublishRequest
}

type prPublishOutput struct {
	Body prPublishResponse
}

type prSyncInput struct {
	RawBody []byte
	Body    prSyncRequest
}

type prSyncOutput struct {
	Body prSyncResponse
}

type prRemoteStatusInput struct {
	PRNumber  string `query:"pr_number" required:"false" doc:"Pull request number"`
	Number    string `query:"number" required:"false" doc:"Alias for pr_number"`
	RemoteURL string `query:"remote_url" required:"false" doc:"Git remote URL"`
	Provider  string `query:"provider" required:"false" doc:"PR provider (gitlab, bitbucket, github)"`
}

type prRemoteStatusOutput struct {
	Body prRemoteStatusResponse
}

type prRemoteCreateInput struct {
	RawBody []byte
	Body    prRemoteCreateRequest
}

type prRemoteCreateOutput struct {
	Body gitcheck.PRInfo
}

type prRemoteImportCommentsInput struct {
	RawBody []byte
	Body    prRemoteImportCommentsRequest
}

type prRemoteImportCommentsOutput struct {
	Body prRemoteImportCommentsResponse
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
	}, func(ctx context.Context, in *prPreviewInput) (*prPreviewOutput, error) {
		resp, err := a.prPreview(ctx, in)
		if err != nil {
			return nil, err
		}
		return &prPreviewOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-pr-publish",
		Method:           http.MethodPost,
		Path:             "/api/pr/publish",
		Summary:          "Push branch to remote and record PR delivery with explicit L4 confirmation (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           publishErrs,
	}, func(ctx context.Context, in *prPublishInput) (*prPublishOutput, error) {
		resp, err := a.prPublish(ctx, in.RawBody)
		if err != nil {
			return nil, err
		}
		return &prPublishOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-pr-sync",
		Method:           http.MethodPost,
		Path:             "/api/pr/sync",
		Summary:          "Check remote merge state for a published PR delivery (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           publishErrs,
	}, func(ctx context.Context, in *prSyncInput) (*prSyncOutput, error) {
		resp, err := a.prSync(ctx, in.RawBody)
		if err != nil {
			return nil, err
		}
		return &prSyncOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-pr-remote-status",
		Method:      http.MethodGet,
		Path:        "/api/pr/remote/status",
		Summary:     "Inspect remote pull request CI status and approvals via provider API (operator-only)",
		Errors:      remoteErrs,
	}, func(ctx context.Context, in *prRemoteStatusInput) (*prRemoteStatusOutput, error) {
		resp, err := a.prRemoteStatus(ctx, in)
		if err != nil {
			return nil, err
		}
		return &prRemoteStatusOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-pr-remote-create",
		Method:           http.MethodPost,
		Path:             "/api/pr/remote/create",
		Summary:          "Create a pull request via remote provider API with L4 confirmation (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           remoteErrs,
	}, func(ctx context.Context, in *prRemoteCreateInput) (*prRemoteCreateOutput, error) {
		resp, err := a.prRemoteCreate(ctx, in.RawBody)
		if err != nil {
			return nil, err
		}
		return &prRemoteCreateOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-pr-remote-import-comments",
		Method:           http.MethodPost,
		Path:             "/api/pr/remote/import-comments",
		Summary:          "Import and IFC-sanitize remote pull request review comments (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           remoteErrs,
	}, func(ctx context.Context, in *prRemoteImportCommentsInput) (*prRemoteImportCommentsOutput, error) {
		resp, err := a.prRemoteImportComments(ctx, in.RawBody)
		if err != nil {
			return nil, err
		}
		return &prRemoteImportCommentsOutput{Body: resp}, nil
	})
}
