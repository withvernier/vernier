package desk

import (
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
	"vernier/internal/desk/locale"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/projection"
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

func registerAPI(a *App, r chi.Router, host string) huma.API {
	r.Use(locale.Middleware)

	cfg := huma.DefaultConfig("Vernier Desk API", "1.0.0")
	cfg.OpenAPIPath = "/api/openapi"
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil

	api := humachi.New(r, cfg)

	registerMailAPI(a, api, host)
	registerGitDiffAPI(a, api)
	if a.project != "" {
		registerWorkAPI(a, api)
		registerPlanCheck(a, api)
	}
	registerZonesAPI(a, api)

	intakeFor(a).RegisterIngestAPI(api)
	registerClaimsAPI(a, api)
	a.coordination().RegisterCoordinatorAPI(api, host)
	a.coordination().RegisterCoordinatorIntakeAPI(api)

	return api
}

func registerPRAPI(a *App, api huma.API) {
	svc := &integrations.PRService{
		DB: a.db, Project: a.project, Repos: a.repos,
		ActiveBranch: branchesFor(a).ActiveBranch, BaseBranch: branchesFor(a).BaseBranch, Lock: lockRepoMerge,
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
		onboarding.RegisterAPI(api, onboardingService(a))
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
			repo, ok := branchesFor(a).ActiveRepo()
			if !ok || a.db == nil {
				return workspace.Response{}, huma.Error409Conflict("Нет активного проекта")
			}
			project := workspace.ProjectContext{Queries: dbgen.New(a.db), Project: a.project, ConfigDir: a.coordination().CoordinatorEngine().ResolvedConfigDir()}
			return a.workspace.Execute(ctx, project, repo, in)
		})
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/workspace", AllowedRoles: []PrincipalRole{RoleOperator}})
}

type hookBindingResponse = runtime.HookBindingResponse
type AgentMergeChecksResponse = merge.AgentMergeChecksResponse

func registerProjectRoutes(a *App, api huma.API, host string) {
	runtime.RegisterHookAPI(api, dbgen.New(a.db), a.project, func() string {
		if a.project == "" {
			return ""
		}
		return a.repos[a.project].Path
	})
	tx := a.transactions()
	runtime.RegisterPairAPI(api, tx)
	runtime.RegisterWaveAPI(api, tx)
	registerOOBAPI(a, api)
	runtime.RegisterRunnerAPI(api, runners(a), host)
	a.coordination().RegisterCoordinatorJournalAPI(api)
	branchesFor(a).RegisterProjectBranchAPI(api)
	registerPRAPI(a, api)
	merge.RegisterChecksAPI(api, branchesFor(a).PrimaryRepo, a.repos)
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

func reviewArtifacts(a *App) *artifacts.Service {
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
	service := reviewArtifacts(a)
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

func resolveReviewArtifactImgPrincipal(a *App, r *http.Request, host string, p Principal) Principal {
	if p.Role == RoleUnknown && r.Method == http.MethodGet && isReviewArtifactContentPath(r.URL.Path) &&
		r.Header.Get("Sec-Fetch-Site") == "same-origin" && credentials(a).HasValidOperatorSessionCookie(r, host) {
		return Principal{Role: RoleOperator, ID: "operator:session"}
	}
	return p
}

func writeArtifactJSON(w http.ResponseWriter, status int, payload any) {
	artifacts.WriteJSON(w, status, payload)
}

func binaryFreshness(a *App, ctx context.Context) (bool, string) {
	if a == nil || a.project == "" {
		return false, ""
	}
	repo, ok := a.repos[a.project]
	if !ok || repo.Path == "" || repo.Key == "demo" {
		return false, ""
	}
	return projection.DetectBinaryFreshnessCached(ctx, repo.Path, repo.Branch, GetBuildInfo())
}

type BuildInfo = projection.BuildInfo

func GetBuildInfo() BuildInfo     { return projection.GetBuildInfo() }
func SetBuildInfo(info BuildInfo) { projection.SetBuildInfo(info) }

func init() {
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodGet,
		Path:         "/api/project/branch",
		AllowedRoles: []PrincipalRole{RoleOperator, RoleAgent},
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodPost,
		Path:         "/api/project/branch",
		AllowedRoles: []PrincipalRole{RoleOperator},
	})
	stateDetailRoles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/tasks/{id}", AllowedRoles: stateDetailRoles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/letters/{id}", AllowedRoles: stateDetailRoles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/reviews/{id}", AllowedRoles: stateDetailRoles})
}
