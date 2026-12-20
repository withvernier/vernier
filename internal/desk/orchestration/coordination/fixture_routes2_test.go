package coordination_test

import (
	"context"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/routes"
)

const (
	maxAPIBodyBytes  = deskkit.MaxAPIBodyBytes
	httpRegistryPath = "/api/graph/http"
)

type (
	FeatureAPIMount = routes.FeatureAPIMount[*App]
	FeatureMuxMount = routes.FeatureMuxMount[*App]
	RouteACLRule    = routes.RouteACLRule
	RouteRegistry   = routes.RouteRegistry[*App]
)

func NewRouteRegistry() *RouteRegistry { return routes.NewRouteRegistry[*App]() }

func RegisterFeatureAPI(name string, mount func(huma.API, *App)) {
	if err := defaultRouteRegistry.RegisterAPI(name, mount); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

func RegisterFeatureMux(name string, mount func(*http.ServeMux, *App)) {
	if err := defaultRouteRegistry.RegisterMux(name, mount); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

func RegisterRouteACL(rule RouteACLRule) {
	if err := defaultRouteRegistry.RegisterACL(rule); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

func applyRegisteredFeatureRoutes(api huma.API, mux *http.ServeMux, a *App) {
	defaultRouteRegistry.ApplyRoutes(api, mux, a)
}

func init() {
	RegisterFeatureMux("http-registry", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+httpRegistryPath, func(w http.ResponseWriter, r *http.Request) { handleHTTPRegistry(a, w, r) })
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: httpRegistryPath, AllowedRoles: []PrincipalRole{RoleOperator}})
}

func handleHTTPRegistry(a *App, w http.ResponseWriter, r *http.Request) {
	routes.ServeCatalog(w, r, a.repos[a.project].Path)
}

func withPrincipal(ctx context.Context, p Principal) context.Context {
	return deskkit.WithPrincipal(ctx, deskkit.Principal(p))
}

func principalFromContext(ctx context.Context) Principal {
	return Principal(deskkit.PrincipalFromContext(ctx))
}

func onboardingService(a *App) *onboarding.Service {
	return a.coordination().OnboardingService(a.onboardingProbes)
}

func registerPRAPI(a *App, api huma.API) {
	svc := &integrations.PRService{
		DB: a.db, Project: a.project, Repos: a.repos,
		ActiveBranch: a.activeBranchName, BaseBranch: branchesFor(a).BaseBranch,
	}
	remote := integrations.PullRequests{Connect: svc.Connect}
	integrations.RegisterPRAPI(api, svc, remote, svc.Publish)
}
