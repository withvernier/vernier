package desk

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"vernier/internal/desk/artifacts"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/locale"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/workspace"
	"vernier/internal/gitcheck"
)

const (
	maxAPIBodyBytes         = deskkit.MaxAPIBodyBytes
	internalAPIErrorMessage = deskkit.InternalAPIErrorMessage
)

// agentAllowedActions is the strict fail-closed allowlist of /api/action commands
// permitted when a request identifies itself with X-VRN-Actor: agent.
// Human decision commands (approve, return, decide, decide_critical, answer, take,
// link, dismiss, endorse_run, verify, request_sync, close_task, create, note) are forbidden.
var agentAllowedActions = map[string]bool{
	"receive":            true,
	"ask":                true,
	"critical":           true,
	"plan":               true,
	"start":              true,
	"stop":               true,
	"submit":             true,
	"taint_run":          true,
	"consult":            true,
	"handoff_offer":      true,
	"handoff_accept":     true,
	"handoff_decline":    true,
	"handoff_cancel":     true,
	"record_input_check": true,
	"sync_input_checks":  true,
}

func mapAPIError(err error) error {
	return deskkit.MapAPIError(err)
}

func (a *App) registerAPI(r chi.Router, host string) huma.API {
	r.Use(locale.Middleware)
	r.Use(a.stateBinaryStaleMiddleware())

	cfg := huma.DefaultConfig("Vernier Desk API", "1.0.0")
	cfg.OpenAPIPath = "/api/openapi"
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil

	api := humachi.New(r, cfg)

	a.registerMailAPI(api, host)
	patchStateSnapshotOpenAPI(api)
	a.registerGitDiffAPI(api)
	if a.project != "" {
		a.registerWorkAPI(api)
		a.registerPlanCheck(api)
	}
	a.registerZonesAPI(api)
	knowledge.RegisterSyncAPI(api, a.buildSyncSnapshot)
	a.registerIngestAPI(api)
	a.registerClaimsAPI(api)
	a.registerCoordinatorAPI(api, host)
	a.registerCoordinatorIntakeAPI(api)

	return api
}

type stateResponseBuffer struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (b *stateResponseBuffer) Header() http.Header { return b.header }

func (b *stateResponseBuffer) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}

func (b *stateResponseBuffer) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

func (a *App) stateBinaryStaleMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodGet || req.URL.Path != "/api/state" {
				next.ServeHTTP(w, req)
				return
			}
			buf := &stateResponseBuffer{header: make(http.Header)}
			next.ServeHTTP(buf, req)

			dst := w.Header()
			for k, vals := range buf.header {
				dst[k] = append([]string(nil), vals...)
			}
			status := buf.status
			if status == 0 {
				status = http.StatusOK
			}
			payload := buf.body.Bytes()
			if status == http.StatusOK {
				stale, reason := a.binaryFreshness(req.Context())
				if enriched, err := injectBinaryStale(payload, stale, reason); err == nil {
					dst.Del("Content-Length")
					payload = enriched
				}
			}
			w.WriteHeader(status)
			_, _ = w.Write(payload)
		})
	}
}

func patchStateSnapshotOpenAPI(api huma.API) {
	oa := api.OpenAPI()
	if oa == nil || oa.Components == nil || oa.Components.Schemas == nil {
		return
	}
	schema := oa.Components.Schemas.Map()["StateSnapshot"]
	if schema == nil {
		return
	}
	if schema.Properties == nil {
		schema.Properties = make(map[string]*huma.Schema)
	}
	schema.Properties["binary_stale"] = &huma.Schema{
		Type:        huma.TypeBoolean,
		Description: "True when the running vrn-desk binary lags behind repository sources or target branch HEAD",
	}
	schema.Properties["binary_stale_reason"] = &huma.Schema{
		Type:        huma.TypeString,
		Description: "Optional diagnostic explaining why the vrn-desk binary is stale",
	}
}

func (a *App) registerPRAPI(api huma.API) {
	svc := &integrations.PRService{
		DB: a.db, Project: a.project, Repos: a.repos,
		ActiveBranch: a.activeBranch, BaseBranch: a.baseBranch, Lock: lockRepoMerge,
	}
	remote := integrations.PullRequests{Connect: func(ctx context.Context, url, provider string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
		client := *svc
		client.Provider = a.prProvider.Load()
		return client.Connect(ctx, url, provider)
	}}

	integrations.RegisterPRAPI(api, svc, remote, func(ctx context.Context, raw []byte) (integrations.PublishResponse, error) {
		delivery := *svc
		if push := a.prPush.Load(); push != nil {
			delivery.Push = *push
		}
		return delivery.Publish(ctx, raw)
	})
}

func init() {
	RegisterFeatureAPI("onboarding", func(api huma.API, a *App) {
		onboarding.RegisterAPI(api, a.onboardingService())
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodGet,
		PathPrefix:   "/api/onboarding/",
		AllowedRoles: []PrincipalRole{RoleOperator},
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodPost,
		PathPrefix:   "/api/onboarding/",
		AllowedRoles: []PrincipalRole{RoleOperator},
	})

	operatorOnly := []PrincipalRole{RoleOperator}
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/pr/preview", AllowedRoles: operatorOnly})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/pr/publish", AllowedRoles: operatorOnly})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/pr/sync", AllowedRoles: operatorOnly})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/pr/remote/create", AllowedRoles: operatorOnly})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/pr/remote/status", AllowedRoles: operatorOnly})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/pr/remote/import-comments", AllowedRoles: operatorOnly})

	RegisterFeatureAPI("workspace", func(api huma.API, a *App) {
		workspace.RegisterAPI(api, func(ctx context.Context, in workspace.Action) (workspace.Response, error) {
			repo, ok := a.activeRepo()
			if !ok || a.db == nil {
				return workspace.Response{}, huma.Error409Conflict("Нет активного проекта")
			}
			project := workspace.ProjectContext{Queries: dbgen.New(a.db), Project: a.project, ConfigDir: a.coordinatorEngine().resolvedConfigDir()}
			return a.workspace.Execute(ctx, project, repo, in)
		})
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/workspace", AllowedRoles: []PrincipalRole{RoleOperator}})
}

type hookBindingResponse = runtime.HookBindingResponse
type AgentMergeChecksResponse = merge.AgentMergeChecksResponse

func (a *App) registerProjectRoutes(api huma.API, host string) {
	runtime.RegisterHookAPI(api, dbgen.New(a.db), a.project, func() string {
		if a.project == "" {
			return ""
		}
		return a.repos[a.project].Path
	})
	runtime.RegisterPairAPI(api, runtime.PairHandlers{Start: a.pairStart, Finish: a.pairFinish, Abort: a.pairAbort})
	runtime.RegisterWaveAPI(api, runtime.WaveHandlers{Spawn: a.waveSpawn, Status: a.waveStatus})
	a.registerOOBAPI(api)
	runtime.RegisterRunnerAPI(api, runtime.RunnerHandlers{
		List:   func(task, part string) RunnersListResponse { return a.runnerManager().list(task, part) },
		Launch: a.launchRunner, Stop: a.stopRunner,
	}, host)
	a.registerCoordinatorJournalAPI(api)
	a.registerProjectBranchAPI(api)
	a.registerPRAPI(api)
	merge.RegisterChecksAPI(api, a.primaryRepo, a.repos)
}

// OpenAPISpecJSON renders the complete OpenAPI 3.1 specification (including
// project-scoped work and plan-check routes) directly from the Huma v2 router
// without requiring a database connection.
func OpenAPISpecJSON() ([]byte, error) {
	const host = "127.0.0.1:8791"
	app := &App{project: "project"}
	h := app.Handler(host)
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/openapi.json", nil)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return nil, fmt.Errorf("openapi export failed with HTTP %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes(), nil
}

func (a *App) reviewArtifacts() *artifacts.Service {
	if a == nil {
		return nil
	}
	return &artifacts.Service{DB: a.db}
}

func init() {
	RegisterFeatureMux("review-artifacts", registerReviewArtifactsMux)
	roles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/review-artifacts", AllowedRoles: roles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/review-artifacts", AllowedRoles: roles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/review-artifacts/{id}/content", AllowedRoles: roles})
}

func registerReviewArtifactsMux(mux *http.ServeMux, a *App) {
	service := a.reviewArtifacts()
	mux.HandleFunc("POST /api/review-artifacts", service.Create)
	mux.HandleFunc("GET /api/review-artifacts", service.List)
	mux.HandleFunc("GET /api/review-artifacts/{id}/content", service.Content)
}

func isReviewArtifactContentPath(path string) bool { return artifacts.IsContentPath(path) }

func apiBodyLimitForRequest(r *http.Request) int64 {
	if r != nil && r.Method == http.MethodPost && r.URL.Path == "/api/review-artifacts" {
		return artifacts.MaxRequestBytes
	}
	return maxAPIBodyBytes
}

func (a *App) resolveReviewArtifactImgPrincipal(r *http.Request, host string, p Principal) Principal {
	if p.Role == RoleUnknown && r.Method == http.MethodGet && isReviewArtifactContentPath(r.URL.Path) &&
		r.Header.Get("Sec-Fetch-Site") == "same-origin" && a.hasValidOperatorSessionCookie(r, host) {
		return Principal{Role: RoleOperator, ID: "operator:session"}
	}
	return p
}

func writeArtifactJSON(w http.ResponseWriter, status int, payload any) {
	artifacts.WriteJSON(w, status, payload)
}
