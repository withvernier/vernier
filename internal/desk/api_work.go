package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/knowledge"
)

type gitStatusResponse struct {
	Target   string            `json:"target"`
	Branches map[string]string `json:"branches"`
}

type knowledgeOutput struct {
	Body knowledge.KnowledgeResponse
}

type knowledgeDocInput struct {
	Path string `query:"path" required:"false" doc:"Relative document path or viking:// resource URI"`
	URI  string `query:"uri" required:"false" doc:"Full viking:// resource URI or relative document path"`
}

type knowledgeDocOutput struct {
	Body knowledge.KnowledgeDocResponse
}

type planDiffInput struct {
	ID string `path:"id"`
}

type planDiffOutput struct {
	Body planDiffResponse
}

type gitStatusInput struct {
	SHA string `path:"sha"`
}

type gitStatusOutput struct {
	Body gitStatusResponse
}

type mergeInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  mergeRequest
}

type mergeOutput struct {
	Body mergeResponse
}

type mergeBatchInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  mergeBatchRequest
}

type mergeBatchOutput struct {
	Body mergeBatchResponse
}

type decideBatchInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  decideBatchRequest
}

type decideBatchOutput struct {
	Body decideBatchResponse
}

type checkWriteInput struct {
	Body writeRequest
}

type checkWriteOutput struct {
	Body checkWriteResponse
}

type checkOutcomeInput struct {
	Body checkOutcomeRequest
}

type checkOutcomeOutput struct {
	Body checkOutcomeResponse
}

func (a *App) registerWorkAPI(api huma.API) {
	a.registerWorkReadAPI(api)
	a.registerWorkMutationAPI(api)
	a.registerBatchWorkAPI(api)
	a.ensureMergePrewarmListener()
}

func (a *App) registerGitDiffAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-git-diff",
		Method:      http.MethodGet,
		Path:        "/api/git/diff",
		Summary:     "Read unified Git code diff for a commit or base..head range",
		Errors: []int{
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *gitDiffInput) (*gitDiffOutput, error) {
		resp, err := a.readGitDiff(ctx, in.Repo, in.Base, in.Head)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &gitDiffOutput{Body: resp}, nil
	})
}

func (a *App) registerWorkReadAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-knowledge",
		Method:      http.MethodGet,
		Path:        "/api/knowledge",
		Summary:     "Read OpenSpec, ADR and C4 catalog from target Git branch",
		Errors: []int{
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusUnprocessableEntity,
			http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, _ *struct{}) (*knowledgeOutput, error) {
		resp, err := a.readKnowledge(ctx)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &knowledgeOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-knowledge-doc",
		Method:      http.MethodGet,
		Path:        "/api/knowledge/doc",
		Summary:     "Read one indexed knowledge document from target Git branch",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusUnprocessableEntity,
			http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, in *knowledgeDocInput) (*knowledgeDocOutput, error) {
		resp, err := a.readKnowledgeDoc(ctx, in.Path, in.URI)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &knowledgeDocOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-plan-diff",
		Method:      http.MethodGet,
		Path:        "/api/plan-diff/{id}",
		Summary:     "Compare consecutive OpenSpec plan revisions",
		Errors: []int{
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *planDiffInput) (*planDiffOutput, error) {
		resp, err := a.readPlanDiff(ctx, in.ID)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &planDiffOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-git-status",
		Method:      http.MethodGet,
		Path:        "/api/git/{sha}",
		Summary:     "Read branch tips for a reviewed commit SHA",
		Errors: []int{
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *gitStatusInput) (*gitStatusOutput, error) {
		resp, err := a.readGitStatus(ctx, in.SHA)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &gitStatusOutput{Body: resp}, nil
	})
}

func (a *App) registerWorkMutationAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-git-merge",
		Method:       http.MethodPost,
		Path:         "/api/git/merge",
		Summary:      "Merge reviewed commits from the project mailbox (A4)",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *mergeInput) (*mergeOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Слияние в целевую ветку доступно только разработчику в Почте.")
		}
		const cmdActor = "developer"
		if in.Body.Background {
			resp, err := a.queueMerge(ctx, cmdActor, in.Body)
			if err != nil {
				return nil, mapAPIError(err)
			}
			return &mergeOutput{Body: resp}, nil
		}
		cmdID := in.Body.CommandID
		hashPayload := in.Body
		hashPayload.CommandID = ""
		resp, err := executeIdempotent(ctx, a, cmdActor, "git_merge", cmdID, hashPayload, func() (mergeResponse, bool, error) {
			res, err := a.mergeFromMail(ctx, in.Body)
			return res, res.Merged, err
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &mergeOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-check-write",
		Method:       http.MethodPost,
		Path:         "/api/check-write",
		Summary:      "Verify write path scope and taint policy for an active work_run",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *checkWriteInput) (*checkWriteOutput, error) {
		resp, err := a.checkWrite(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &checkWriteOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-check-outcome",
		Method:       http.MethodPost,
		Path:         "/api/check-outcome",
		Summary:      "Record authoritative Stop-gate check outcomes for an active work_run",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *checkOutcomeInput) (*checkOutcomeOutput, error) {
		resp, err := a.executeRecordCheckOutcome(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &checkOutcomeOutput{Body: resp}, nil
	})
}

func (a *App) registerBatchWorkAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-git-merge-batch",
		Method:       http.MethodPost,
		Path:         "/api/git/merge-batch",
		Summary:      "Batch-merge compatible reviewed branches in one atomic update (A4)",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *mergeBatchInput) (*mergeBatchOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Пакетное слияние в целевую ветку доступно только разработчику в Почте.")
		}
		const cmdActor = "developer"
		cmdID := in.Body.CommandID
		hashPayload := in.Body
		hashPayload.CommandID = ""
		resp, err := executeIdempotent(ctx, a, cmdActor, "git_merge_batch", cmdID, hashPayload, func() (mergeBatchResponse, bool, error) {
			res, err := a.mergeBatchFromMail(ctx, in.Body)
			return res, res.Merged, err
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &mergeBatchOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-decisions-batch",
		Method:       http.MethodPost,
		Path:         "/api/decisions/batch",
		Summary:      "Apply atomic cross-task review decisions with fail-closed risk and A3 guards",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *decideBatchInput) (*decideBatchOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Пакетные решения доступны только разработчику в Почте.")
		}
		const cmdActor = "developer"
		cmdID := in.Body.CommandID
		hashPayload := in.Body
		hashPayload.CommandID = ""
		resp, err := executeIdempotent(ctx, a, cmdActor, "decide_batch", cmdID, hashPayload, func() (decideBatchResponse, bool, error) {
			res, err := a.executeDecideBatch(ctx, in.Body)
			return res, false, err
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &decideBatchOutput{Body: resp}, nil
	})
}
