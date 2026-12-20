package transaction_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

var agentAllowedActions = map[string]bool{
	"receive": true, "ask": true, "critical": true, "plan": true, "start": true,
	"stop": true, "submit": true, "taint_run": true, "consult": true,
	"handoff_offer": true, "handoff_accept": true, "handoff_decline": true,
	"handoff_cancel": true, "record_input_check": true, "sync_input_checks": true,
}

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
	a.credentials()
	r := chi.NewRouter()
	r.Use(a.securityMiddleware(host))

	cfg := huma.DefaultConfig("Vernier Desk Test API", "1.0.0")
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath, cfg.CreateHooks = "", "", "", nil
	api := humachi.New(r, cfg)

	a.registerCoreAPI(api)
	a.registerWorkAPI(api)
	a.registerExtraAPI(api)

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		a.credentials().IssueOperatorSessionCookie(w, req, host)
		w.WriteHeader(http.StatusOK)
	})
	return r
}

func (a *App) securityMiddleware(host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if r.Host != host || (strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Sec-Fetch-Site") == "cross-site") {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Откройте приложение по локальному адресу")
				return
			}
			hasBearer := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
			if strings.HasPrefix(r.URL.Path, "/api/") {
				if hasBearer {
					if orig := r.Header.Get("Origin"); orig != "" && orig != "http://"+host {
						deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
						return
					}
				} else if r.Header.Get("X-VRN-Desk") != "1" || (r.Method == http.MethodPost && r.Header.Get("Origin") != "http://"+host) {
					deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недоступный источник")
					return
				}
			}
			p := a.credentials().ResolvePrincipal(r, host)
			if strings.HasPrefix(r.URL.Path, "/api/") && !canAccessTestAPI(p, r.Method, r.URL.Path) {
				deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Недостаточно прав для выполнения операции.")
				return
			}
			next.ServeHTTP(w, r.WithContext(deskkit.WithPrincipal(r.Context(), p)))
		})
	}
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

func (a *App) registerCoreAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-state", Method: http.MethodGet, Path: "/api/state",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body stateEnvelope }, error) {
		var raw json.RawMessage
		if err := a.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			filtered, err := projection.FilterStateForAgent(raw)
			if err != nil {
				return nil, deskkit.MapAPIError(err)
			}
			raw = filtered
		}
		policy := a.transactions().LoadActivePolicy()
		risks := reviewpolicy.ComputeRisksWithPolicy(raw, policy)
		return &struct{ Body stateEnvelope }{Body: stateEnvelope{Data: raw, Risks: risks}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-action", Method: http.MethodPost, Path: "/api/action", SkipValidateBody: true,
	}, func(ctx context.Context, in *struct {
		Actor string `header:"X-VRN-Actor"`
		Body  Command
	}) (*struct{ Body transaction.Result }, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && (!p.IsAgent() || !agentAllowedActions[strings.TrimSpace(in.Body.Action)]) {
			return nil, huma.Error403Forbidden("Действие доступно только разработчику в Почте.")
		}
		payload := in.Body
		payload.CommandID = ""
		store := &commands.Store{DB: a.db}
		res, err := commands.ExecuteIdempotent(ctx, store, p.CommandActor(), "action", in.Body.CommandID, payload, func() (transaction.Result, bool, error) {
			r, e := a.change(ctx, in.Body)
			return r, false, e
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body transaction.Result }{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-command-status", Method: http.MethodGet, Path: "/api/commands/{id}",
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{ Body commands.CommandRecord }, error) {
		p := deskkit.PrincipalFromContext(ctx)
		rec, err := (&commands.Store{DB: a.db}).GetCommandRecord(ctx, in.ID)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !p.IsOperator() && rec.Actor != string(p.Role) {
			return nil, huma.Error403Forbidden("Доступ к чужой команде запрещён.")
		}
		return &struct{ Body commands.CommandRecord }{Body: rec}, nil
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
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body transaction.CheckWriteResponse }{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-check-outcome", Method: http.MethodPost, Path: "/api/check-outcome",
	}, func(ctx context.Context, in *struct{ Body transaction.CheckOutcomeRequest }) (*struct{ Body transaction.CheckOutcomeResponse }, error) {
		resp, err := a.transactions().ExecuteRecordCheckOutcome(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body transaction.CheckOutcomeResponse }{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-plan-diff", Method: http.MethodGet, Path: "/api/plan-diff/{id}",
	}, func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*struct{ Body reviewpolicy.PlanDiffResponse }, error) {
		resp, err := reviewpolicy.ReadPlanDiff(ctx, dbgen.New(a.db), a.project, in.ID)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body reviewpolicy.PlanDiffResponse }{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "check-prepared-commit", Method: http.MethodGet, Path: "/api/plan-check/{id}",
	}, func(ctx context.Context, in *planCheckInput) (*struct{ Body gitcheck.PlanCheck }, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		report, err := checkPreparedCommit(a, ctx, in)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body gitcheck.PlanCheck }{Body: report}, nil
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
