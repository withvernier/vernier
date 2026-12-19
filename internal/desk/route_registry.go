package desk

import (
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/routes"
)

type FeatureAPIMount = routes.FeatureAPIMount[*App]
type FeatureMuxMount = routes.FeatureMuxMount[*App]
type RouteACLRule = routes.RouteACLRule
type RouteRegistry = routes.RouteRegistry[*App]

func NewRouteRegistry() *RouteRegistry { return routes.NewRouteRegistry[*App]() }

var defaultRouteRegistry = NewRouteRegistry()

// RegisterFeatureAPI registers a named Huma v2 mount hook in the default registry.
// It panics on invalid or duplicate registrations so startup fails closed.
func RegisterFeatureAPI(name string, mount func(huma.API, *App)) {
	if err := defaultRouteRegistry.RegisterAPI(name, mount); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

// RegisterFeatureMux registers a named raw http.ServeMux mount hook in the default registry.
// It panics on invalid or duplicate registrations so startup fails closed.
func RegisterFeatureMux(name string, mount func(*http.ServeMux, *App)) {
	if err := defaultRouteRegistry.RegisterMux(name, mount); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

// RegisterRouteACL registers an explicit role allowlist rule in the default registry.
// It panics on empty roles, invalid paths, boundary violations, or conflicting rules.
func RegisterRouteACL(rule RouteACLRule) {
	if err := defaultRouteRegistry.RegisterACL(rule); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
}

func applyRegisteredFeatureRoutes(api huma.API, mux *http.ServeMux, a *App) {
	defaultRouteRegistry.ApplyRoutes(api, mux, a)
}

const httpRegistryPath = "/api/graph/http"

func init() {
	RegisterFeatureMux("http-registry", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+httpRegistryPath, a.handleHTTPRegistry)
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: httpRegistryPath, AllowedRoles: []PrincipalRole{RoleOperator}})
}

func (a *App) handleHTTPRegistry(w http.ResponseWriter, r *http.Request) {
	routes.ServeCatalog(w, r, a.repos[a.project].Path)
}

const longRunningWriteTimeout = 6 * time.Minute

func isLongRunningWriteRoute(method, path string) bool {
	return routes.IsLongRunningWriteRoute(method, path)
}

func (a *App) operationResponseTimeout(path string) time.Duration {
	switch routes.StripProjectAPIPrefix(path) {
	case "/api/coordinator/chief/wake":
		return max(longRunningWriteTimeout, coord.ChiefRecoveryBudget(a.coordinatorEngine().executionConfig()))
	case "/api/coordinator/journal/digest":
		return max(longRunningWriteTimeout, a.coordinatorEngine().executionConfig().ChiefExecutionTimeout()+15*time.Second)
	case "/api/coordinator/intake", "/api/coordinator/intake/enqueue":
		return synchronousIntakeJobBudget(a.coordinatorEngine().executionConfig().IntakeExecutionTimeout()) + 15*time.Second
	case "/api/git/merge", "/api/git/merge-batch":
		return a.mergeResponseTimeout()
	default:
		return longRunningWriteTimeout
	}
}

func (a *App) mergeResponseTimeout() time.Duration {
	return max(longRunningWriteTimeout, a.mergeOperationBudget()+15*time.Second)
}

func (a *App) longRunningWriteDeadlineMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isLongRunningWriteRoute(r.Method, r.URL.Path) {
			var deadline time.Time
			if timeout := a.operationResponseTimeout(r.URL.Path); timeout > 0 {
				deadline = time.Now().Add(timeout)
			}
			_ = http.NewResponseController(w).SetWriteDeadline(deadline)
		}
		next.ServeHTTP(w, r)
	})
}
