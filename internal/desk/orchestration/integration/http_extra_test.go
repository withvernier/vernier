package integration_test

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/observability"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
)

func apiBodyLimitForRequest(r *http.Request) int64 {
	if r != nil && r.Method == http.MethodPost && r.URL.Path == "/api/review-artifacts" {
		return artifacts.MaxRequestBytes
	}
	return maxAPIBodyBytes
}

func resolveReviewArtifactImgPrincipal(a *App, r *http.Request, host string, p deskkit.Principal) deskkit.Principal {
	if p.Role == deskkit.RoleUnknown && r.Method == http.MethodGet && artifacts.IsContentPath(r.URL.Path) &&
		r.Header.Get("Sec-Fetch-Site") == "same-origin" && credentials(a).HasValidOperatorSessionCookie(r, host) {
		return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:session"}
	}
	return p
}

func claimCommand[T any](a *App) knowledge.ClaimCommand[T] {
	return func(ctx context.Context, operation, id string, payload any, apply func() (T, bool, error)) (T, error) {
		return commands.ExecuteIdempotent(ctx, commandsFor(a), "developer", operation, id, payload, apply)
	}
}

func (a *App) registerExtraAPI(featureMux *http.ServeMux, api huma.API) {
	featureMux.HandleFunc("GET /api/events", a.handleEvents)
	svc := reviewArtifacts(a)
	featureMux.HandleFunc("POST /api/review-artifacts", svc.Create)
	featureMux.HandleFunc("GET /api/review-artifacts", svc.List)
	featureMux.HandleFunc("GET /api/review-artifacts/{id}/content", svc.Content)

	runtime.RegisterHookAPI(api, dbgen.New(a.db), a.project, func() string {
		if repo, ok := a.primaryRepo(); ok {
			return repo.Path
		}
		return ""
	})

	a.registerDecideBatchAPI(api)
	a.registerOOBAndDayAPI(api)
	knowledge.ClaimHandlers{
		Claims:   a.claims,
		Create:   claimCommand[knowledge.ClaimView](a),
		Evidence: claimCommand[knowledge.ClaimEvidenceRecord](a),
	}.Register(api)
}

func (a *App) registerDecideBatchAPI(api huma.API) {
	type decideBatchInput struct {
		Body transaction.DecideBatchRequest
	}
	type decideBatchOutput struct {
		Body transaction.DecideBatchResponse
	}
	huma.Register(api, huma.Operation{
		OperationID:  "post-decisions-batch",
		Method:       http.MethodPost,
		Path:         "/api/decisions/batch",
		MaxBodyBytes: maxAPIBodyBytes,
	}, func(ctx context.Context, in *decideBatchInput) (*decideBatchOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Пакетные решения доступны только разработчику в Почте.")
		}
		payload := in.Body
		payload.CommandID = ""
		resp, err := commands.ExecuteIdempotent(ctx, commandsFor(a), "developer", "decide_batch", in.Body.CommandID, payload, func() (transaction.DecideBatchResponse, bool, error) {
			res, err := a.transactions().ExecuteDecideBatch(ctx, in.Body)
			return res, false, err
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &decideBatchOutput{Body: resp}, nil
	})
}

func (a *App) registerOOBAndDayAPI(api huma.API) {
	type oobDriftInput struct {
		ID string `path:"id"`
	}
	type oobDriftOutput struct {
		Body integration.OobDriftCheckResponse
	}
	huma.Register(api, huma.Operation{
		OperationID: "post-oob-check-drift",
		Method:      http.MethodPost,
		Path:        "/api/oob/{id}/check-drift",
	}, func(ctx context.Context, in *oobDriftInput) (*oobDriftOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Недостаточно прав для проверки дрейфа.")
		}
		rawID := strings.TrimSpace(in.ID)
		if rawID == "" {
			return nil, huma.Error400BadRequest("Укажите идентификатор или SHA коммита.")
		}
		resp, err := a.mergeService().CheckOOBDrift(ctx, p, rawID)
		if errors.Is(err, integration.ErrOOBNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &oobDriftOutput{Body: resp}, nil
	})

	type daySummaryOutput struct {
		Body observability.DaySummaryResponse
	}
	huma.Register(api, huma.Operation{
		OperationID: "get-day-summary",
		Method:      http.MethodGet,
		Path:        "/api/day",
	}, func(ctx context.Context, _ *struct{}) (*daySummaryOutput, error) {
		metrics := &observability.Metrics{
			DB:      a.db,
			Project: a.project,
			Reports: observability.NewReports(a.db, a.readState, observability.L4Codes{
				MissingCmd:  l4CodeMissingCmd,
				CheckFailed: l4CodeCheckFailed,
				DirtyEval:   l4CodeDirtyEval,
			}),
		}
		resp, err := metrics.DaySummary(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &daySummaryOutput{Body: resp}, nil
	})
}
