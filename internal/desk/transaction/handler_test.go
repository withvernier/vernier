package transaction_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type stateEnvelope struct {
	Data  json.RawMessage                     `json:"data"`
	Risks map[string]reviewpolicy.RiskProfile `json:"risks,omitempty"`
	Scope string                              `json:"scope,omitempty"`
}

type planCheckInput struct {
	ID   int64  `path:"id" minimum:"1"`
	Plan int    `query:"plan" minimum:"1" required:"true"`
	Part int    `query:"part" minimum:"1" required:"true"`
	Base string `query:"base" required:"true"`
	SHA  string `query:"sha" required:"true"`
	Ref  string `query:"ref" required:"true"`
}

func (a *App) Handler(host string) http.Handler {
	b := a.base()
	creds := b.Credentials()
	r, api := harness.NewHumaRouter("Vernier Desk Test API", "", harness.SecurityMiddleware(harness.SecurityOptions{
		Host: host, Creds: creds, CanAccess: canAccessTestAPI,
	}))
	a.registerStateAPI(api)
	harness.RegisterCoreAPI(api, harness.CoreAPIOptions{
		Base: b, Change: a.change, CheckAgentAction: true, Idempotent: true, RegisterCommands: true, SkipState: true,
	})
	a.registerWorkAPI(api)
	a.registerExtraAPI(api)
	harness.RegisterRootCookie(r, creds, host)
	return r
}

func canAccessTestAPI(p deskkit.Principal, method, path string) bool {
	if p.IsOperator() {
		return true
	}
	if !p.IsAgent() {
		return false
	}
	switch {
	case path == "/api/state" && method == http.MethodGet:
		return true
	case path == "/api/action" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/commands/") && method == http.MethodGet:
		return true
	case (path == "/api/check-write" || path == "/api/check-outcome") && method == http.MethodPost:
		return true
	case (path == "/api/find" || path == "/api/search") && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/plan-diff/") && method == http.MethodGet:
		return true
	case path == "/api/zones" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case path == "/api/blobs" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/blobs/") && method == http.MethodGet:
		return true
	case path == "/api/hook/binding" && method == http.MethodGet:
		return true
	case path == "/api/waves/spawn" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/waves/") && method == http.MethodGet:
		return true
	default:
		return false
	}
}

func (a *App) registerStateAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-state", Method: http.MethodGet, Path: "/api/state",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body stateEnvelope }, error) {
		raw, err := a.base().ReadRawState(ctx)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			if raw, err = harness.FilterStateForAgent(raw); err != nil {
				return nil, deskkit.MapAPIError(err)
			}
		}
		risks := reviewpolicy.ComputeRisksWithPolicy(raw, a.transactions().LoadActivePolicy())
		return &struct{ Body stateEnvelope }{Body: stateEnvelope{Data: raw, Risks: risks}}, nil
	})
}

func (a *App) registerWorkAPI(api huma.API) {
	if a.project == "" {
		return
	}
	huma.Register(api, huma.Operation{
		OperationID: "post-check-write", Method: http.MethodPost, Path: "/api/check-write",
	}, func(ctx context.Context, in *struct{ Body transaction.WriteRequest }) (*struct{ Body transaction.CheckWriteResponse }, error) {
		resp, err := a.transactions().CheckWrite(ctx, in.Body)
		return &struct{ Body transaction.CheckWriteResponse }{Body: resp}, deskkit.MapAPIError(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-check-outcome", Method: http.MethodPost, Path: "/api/check-outcome",
	}, func(ctx context.Context, in *struct{ Body transaction.CheckOutcomeRequest }) (*struct{ Body transaction.CheckOutcomeResponse }, error) {
		resp, err := a.transactions().ExecuteRecordCheckOutcome(ctx, in.Body)
		return &struct{ Body transaction.CheckOutcomeResponse }{Body: resp}, deskkit.MapAPIError(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "get-plan-diff", Method: http.MethodGet, Path: "/api/plan-diff/{id}",
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{ Body reviewpolicy.PlanDiffResponse }, error) {
		resp, err := reviewpolicy.ReadPlanDiff(ctx, dbgen.New(a.db), a.project, in.ID)
		return &struct{ Body reviewpolicy.PlanDiffResponse }{Body: resp}, deskkit.MapAPIError(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "check-prepared-commit", Method: http.MethodGet, Path: "/api/plan-check/{id}",
	}, func(ctx context.Context, in *planCheckInput) (*struct{ Body gitcheck.PlanCheck }, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		report, err := checkPreparedCommit(a, ctx, in)
		return &struct{ Body gitcheck.PlanCheck }{Body: report}, deskkit.MapAPIError(err)
	})
}

func (a *App) registerExtraAPI(api huma.API) {
	zones := func() *knowledge.Zones { return &knowledge.Zones{Queries: dbgen.New(a.db), Project: a.project} }
	knowledge.RegisterZonesAPI(api, zones, a.transactions().CheckAnyActiveRunTaint)
	runtime.RegisterHookAPI(api, dbgen.New(a.db), a.project, func() string {
		if a.project == "" {
			return ""
		}
		return a.repos[a.project].Path
	})
	runtime.RegisterPairAPI(api, runtime.PairHandlers{
		Start: a.transactions().PairStart, Finish: a.transactions().PairFinish, Abort: a.transactions().PairAbort,
	})
	runtime.RegisterWaveAPI(api, runtime.WaveHandlers{
		Spawn: a.transactions().WaveSpawn, Status: a.transactions().WaveStatus,
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-find", Method: http.MethodPost, Path: "/api/find",
	}, func(_ context.Context, _ *struct{}) (*struct{}, error) {
		return nil, huma.NewError(http.StatusNotImplemented, "search unconfigured")
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-search", Method: http.MethodPost, Path: "/api/search",
	}, func(_ context.Context, _ *struct{}) (*struct {
		Status int
		Body   struct {
			Status string `json:"status"`
		}
	}, error) {
		return &struct {
			Status int
			Body   struct {
				Status string `json:"status"`
			}
		}{Status: http.StatusNotImplemented, Body: struct {
			Status string `json:"status"`
		}{Status: "unconfigured"}}, nil
	})
}

func checkPreparedCommit(a *App, ctx context.Context, in *planCheckInput) (gitcheck.PlanCheck, error) {
	var empty gitcheck.PlanCheck
	repo, ok := a.repos[a.project]
	if !ok || repo.Key != a.project || a.project == "" {
		return empty, huma.Error404NotFound("Проект недоступен.")
	}
	row, err := dbgen.New(a.db).PlanCheckGetPendingSubmission(ctx, dbgen.PlanCheckGetPendingSubmissionParams{
		Repo: a.project, ID: in.ID, PlanRev: int32(in.Plan), ArtifactRef: in.Ref,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, huma.Error404NotFound("Обновите план и повторите сверку.")
	}
	if err != nil {
		return empty, err
	}
	var bundle openspec.Bundle
	if len(row.Bundle) > 0 {
		if err := json.Unmarshal(row.Bundle, &bundle); err != nil {
			return empty, err
		}
	}
	var rows []Criteria
	if json.Unmarshal([]byte(row.Body), &rows) != nil || in.Part < 1 || in.Part > len(rows) || strings.TrimSpace(row.Branch) == "" {
		return empty, problem("Проверьте версию плана и номер критерия.")
	}
	repo.Branch = strings.TrimSpace(row.Branch)
	files, dir := map[string]string{}, ""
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
