package desk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type gitStatusResponse struct {
	Target   string            `json:"target"`
	Branches map[string]string `json:"branches"`
}

type knowledgeOutput struct {
	Body knowledge.KnowledgeResponse
}

type knowledgeDocInput struct {
	Path string `query:"path" required:"false" doc:"Relative document path or vernier:// (or legacy viking://) resource URI"`
	URI  string `query:"uri" required:"false" doc:"Full vernier:// (or legacy viking://) resource URI or relative document path"`
}

type knowledgeDocOutput struct {
	Body knowledge.KnowledgeDocResponse
}

type planDiffInput struct {
	ID string `path:"id"`
}

type planDiffOutput struct {
	Body reviewpolicy.PlanDiffResponse
}

type gitStatusInput struct {
	SHA string `path:"sha"`
}

type gitStatusOutput struct {
	Body gitStatusResponse
}

type mergeInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  integration.MergeRequest
}

type mergeOutput struct {
	Body integration.MergeResponse
}

type mergeBatchInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  integration.MergeBatchRequest
}

type mergeBatchOutput struct {
	Body integration.MergeBatchResponse
}

type mergeBatchPlanInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  integration.MergeBatchRequest
}

type mergeBatchPlanOutput struct {
	Body integration.BatchRiskPlan
}

type decideBatchInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  transaction.DecideBatchRequest
}

type decideBatchOutput struct {
	Body transaction.DecideBatchResponse
}

type checkWriteInput struct {
	Body transaction.WriteRequest
}

type checkWriteOutput struct {
	Body transaction.CheckWriteResponse
}

type checkOutcomeInput struct {
	Body transaction.CheckOutcomeRequest
}

type checkOutcomeOutput struct {
	Body transaction.CheckOutcomeResponse
}

func registerWorkAPI(a *App, api huma.API) {
	registerWorkReadAPI(a, api)
	registerPlanDraftAPI(a, api)
	registerWorkMutationAPI(a, api)
	registerBatchWorkAPI(a, api)
	a.mergeService().EnsureMergePrewarmListener()
}

func registerGitDiffAPI(a *App, api huma.API) {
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
	}, func(ctx context.Context, in *knowledge.GitDiffInput) (*knowledge.GitDiffOutput, error) {
		resp, err := knowledge.ReadGitDiff(ctx, a.repos, a.project, in.Repo, in.Base, in.Head)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &knowledge.GitDiffOutput{Body: resp}, nil
	})
}

func registerWorkReadAPI(a *App, api huma.API) {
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
		resp, err := searchFor(a).ReadKnowledge(ctx)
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
		if isVernierV3URI(in.Path) || isVernierV3URI(in.URI) {
			ctx = knowledge.WithVernierURIContext(ctx, vernierURIContext(a))
		}
		resp, err := searchFor(a).ReadKnowledgeDoc(ctx, in.Path, in.URI)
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
		resp, err := reviewpolicy.ReadPlanDiff(ctx, dbgen.New(a.db), a.project, in.ID)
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
		resp, err := readGitStatus(a, ctx, in.SHA)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &gitStatusOutput{Body: resp}, nil
	})
}

func registerWorkMutationAPI(a *App, api huma.API) {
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
		const cmdActor = "developer"
		if in.Body.Background {
			resp, err := a.mergeService().QueueMerge(ctx, cmdActor, in.Body)
			if err != nil {
				return nil, mapAPIError(err)
			}
			return &mergeOutput{Body: resp}, nil
		}
		cmdID := in.Body.CommandID
		hashPayload := in.Body
		hashPayload.CommandID = ""
		resp, err := commands.ExecuteIdempotent(ctx, commandsFor(a), cmdActor, "git_merge", cmdID, hashPayload, func() (integration.MergeResponse, bool, error) {
			res, err := a.mergeService().MergeFromMail(ctx, in.Body)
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
		resp, err := a.transactions().CheckWrite(ctx, in.Body)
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
		resp, err := a.transactions().ExecuteRecordCheckOutcome(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &checkOutcomeOutput{Body: resp}, nil
	})
}

func registerBatchWorkAPI(a *App, api huma.API) {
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
		const cmdActor = "developer"
		if in.Body.Background {
			resp, err := a.mergeService().QueueMergeBatch(
				ctx,
				in.Body,
				func(rCtx context.Context, id string, payload integration.MergeBatchRequest, running bool) (*integration.MergeBatchResponse, error) {
					existing, err := commandsFor(a).ReserveCommand(rCtx, cmdActor, "git_merge_batch", id, payload)
					if err != nil || existing == nil {
						return nil, err
					}
					if existing.Status == commandStatusReserved && running {
						return &integration.MergeBatchResponse{Pending: true}, nil
					}
					replay, err := commands.ReplayCommand[integration.MergeBatchResponse](existing)
					return &replay, err
				},
				func(rCtx context.Context, id string, run func() (integration.MergeBatchResponse, bool, error)) {
					_, _ = commands.RunReserved(rCtx, commandsFor(a), id, func() (integration.MergeBatchResponse, bool, error) {
						result, applied, err := run()
						return result, applied, mapAPIError(err)
					})
				},
			)
			if err != nil {
				return nil, mapAPIError(err)
			}
			return &mergeBatchOutput{Body: resp}, nil
		}
		cmdID := in.Body.CommandID
		hashPayload := in.Body
		hashPayload.CommandID = ""
		resp, err := commands.ExecuteIdempotent(ctx, commandsFor(a), cmdActor, "git_merge_batch", cmdID, hashPayload, func() (integration.MergeBatchResponse, bool, error) {
			res, err := a.mergeService().MergeBatchFromMail(ctx, in.Body)
			return res, res.Merged, err
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &mergeBatchOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-git-merge-batch-plan",
		Method:       http.MethodPost,
		Path:         "/api/git/merge-batch/plan",
		Summary:      "Compute read-only BLRD risk profile and safe sub-batch split for merge candidates",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *mergeBatchPlanInput) (*mergeBatchPlanOutput, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		resp, err := a.mergeService().PlanSafeBatches(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &mergeBatchPlanOutput{Body: resp}, nil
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
		const cmdActor = "developer"
		cmdID := in.Body.CommandID
		hashPayload := in.Body
		hashPayload.CommandID = ""
		resp, err := commands.ExecuteIdempotent(ctx, commandsFor(a), cmdActor, "decide_batch", cmdID, hashPayload, func() (transaction.DecideBatchResponse, bool, error) {
			res, err := a.transactions().ExecuteDecideBatch(ctx, in.Body)
			return res, false, err
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &decideBatchOutput{Body: resp}, nil
	})
}

type planCheckInput struct {
	ID   int64  `path:"id" minimum:"1"`
	Plan int    `query:"plan" minimum:"1" required:"true"`
	Part int    `query:"part" minimum:"1" required:"true"`
	Base string `query:"base" required:"true"`
	SHA  string `query:"sha" required:"true"`
	Ref  string `query:"ref" required:"true"`
}
type planCheckOutput struct {
	Body gitcheck.PlanCheck
}

func registerPlanCheck(a *App, api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "check-prepared-commit", Method: http.MethodGet, Path: "/api/plan-check/{id}",
		Summary: "Compare an explicit commit with one part of the current plan",
	}, func(ctx context.Context, in *planCheckInput) (*planCheckOutput, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		report, err := checkPreparedCommit(a, ctx, in)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &planCheckOutput{Body: report}, nil
	})
}

func checkPreparedCommit(a *App, ctx context.Context, in *planCheckInput) (gitcheck.PlanCheck, error) {
	var empty gitcheck.PlanCheck
	var body string
	var bundle openspec.Bundle
	var branch string
	repo, ok := a.repos[a.project]
	if !ok || repo.Key != a.project || a.project == "" {
		return empty, huma.Error404NotFound("Проект недоступен.")
	}
	row, err := dbgen.New(a.db).PlanCheckGetPendingSubmission(ctx, dbgen.PlanCheckGetPendingSubmissionParams{
		Repo:        a.project,
		ID:          in.ID,
		PlanRev:     int32(in.Plan),
		ArtifactRef: in.Ref,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, huma.Error404NotFound("Обновите план и повторите сверку.")
	}
	if err != nil {
		return empty, err
	}
	body = row.Body
	branch = row.Branch
	if len(row.Bundle) > 0 {
		if err := json.Unmarshal(row.Bundle, &bundle); err != nil {
			return empty, err
		}
	}
	var rows []Criteria
	if json.Unmarshal([]byte(body), &rows) != nil || in.Part < 1 || in.Part > len(rows) || strings.TrimSpace(branch) == "" {
		return empty, problem("Проверьте версию плана и номер критерия.")
	}
	repo.Branch = strings.TrimSpace(branch)
	files := map[string]string{}
	dir := ""
	if bundle.Change != "" {
		dir = "openspec/changes/" + bundle.Change + "/specs"
		for _, file := range bundle.Files {
			files[file.Path] = file.Body
		}
	}
	report, err := repo.CheckPlan(ctx, in.Base, in.SHA, rows[in.Part-1].Paths, dir, files)
	if err != nil {
		return empty, problem("Проверьте полные SHA базы и коммита, их доступность и порядок в истории Git.")
	}
	return report, nil
}

// PlanDraftProvenanceInput carries optional letter provenance metadata used to
// evaluate whether a parsed vrn-plan draft comes from a trusted source.
type PlanDraftProvenanceInput struct {
	Channel         string `json:"channel,omitempty" required:"false"`
	SenderKind      string `json:"sender_kind,omitempty" required:"false"`
	Integrity       string `json:"integrity,omitempty" required:"false"`
	Confidentiality string `json:"confidentiality,omitempty" required:"false"`
}

// PlanDraftParseRequest is the JSON request payload for POST /api/plan-draft/parse.
type PlanDraftParseRequest struct {
	Body       string                    `json:"body"`
	Imported   bool                      `json:"imported,omitempty" required:"false"`
	Private    bool                      `json:"private,omitempty" required:"false"`
	Provenance *PlanDraftProvenanceInput `json:"provenance,omitempty" required:"false"`
}

// PlanDraftParseResponse reports the authoritative parse result of a vrn-plan
// fence and whether its provenance is trusted for automatic plan draft intake.
type PlanDraftParseResponse struct {
	Found             bool                   `json:"found"`
	Valid             bool                   `json:"valid"`
	Error             string                 `json:"error,omitempty"`
	Rows              []transaction.Criteria `json:"rows,omitempty"`
	TrustedProvenance bool                   `json:"trusted_provenance"`
}

type planDraftParseInput struct {
	Body PlanDraftParseRequest
}

type planDraftParseOutput struct {
	Body PlanDraftParseResponse
}

func registerPlanDraftAPI(_ *App, api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "parse-plan-draft",
		Method:       http.MethodPost,
		Path:         "/api/plan-draft/parse",
		Tags:         []string{"Work"},
		Summary:      "Parse a top-level vrn-plan draft block and evaluate provenance trust",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, func(_ context.Context, in *planDraftParseInput) (*planDraftParseOutput, error) {
		return &planDraftParseOutput{Body: parsePlanDraft(in.Body)}, nil
	})
}

func parsePlanDraft(req PlanDraftParseRequest) PlanDraftParseResponse {
	var prov *transaction.LetterDraftProvenance
	if req.Provenance != nil {
		prov = &transaction.LetterDraftProvenance{
			Channel:         req.Provenance.Channel,
			SenderKind:      req.Provenance.SenderKind,
			Integrity:       req.Provenance.Integrity,
			Confidentiality: req.Provenance.Confidentiality,
		}
	}
	trusted := transaction.IsTrustedPlanDraftProvenance(req.Imported, req.Private, prov)
	rows, found, err := transaction.ExtractProposalPlanDraft(req.Body)
	if !found {
		return PlanDraftParseResponse{
			Found:             false,
			Valid:             false,
			TrustedProvenance: trusted,
		}
	}
	if err != nil {
		return PlanDraftParseResponse{
			Found:             true,
			Valid:             false,
			Error:             err.Error(),
			TrustedProvenance: trusted,
		}
	}
	return PlanDraftParseResponse{
		Found:             true,
		Valid:             true,
		Rows:              rows,
		TrustedProvenance: trusted,
	}
}
