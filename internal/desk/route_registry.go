package desk

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/routes"
)

type FeatureAPIMount = routes.FeatureAPIMount[*App]
type FeatureMuxMount = routes.FeatureMuxMount[*App]
type RouteACLRule = routes.RouteACLRule
type RouteRegistry = routes.RouteRegistry[*App]

func NewRouteRegistry() *RouteRegistry { return routes.NewRouteRegistry[*App]() }

const httpRegistryPath = "/api/graph/http"

// newDeskRouteRegistry assembles the complete Desk feature mounts and
// declarative deny-by-default ACL registry without package-global init() state.
func newDeskRouteRegistry() *RouteRegistry {
	reg := NewRouteRegistry()
	if err := routes.RegisterDefaultACL(reg); err != nil {
		panic(fmt.Sprintf("desk route registry: %v", err))
	}
	reg.MustRegisterMux("http-registry", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+httpRegistryPath, func(w http.ResponseWriter, r *http.Request) { handleHTTPRegistry(a, w, r) })
	})
	registerCoreFeatureRoutes(reg)
	registerMetricsFeatureRoutes(reg)
	registerRetrievalFeatureRoutes(reg)
	return reg
}

func handleHTTPRegistry(a *App, w http.ResponseWriter, r *http.Request) {
	routes.ServeCatalog(w, r, a.repos[a.project].Path)
}

const longRunningWriteTimeout = 6 * time.Minute

func isLongRunningWriteRoute(method, path string) bool {
	return routes.IsLongRunningWriteRoute(method, path)
}

func operationResponseTimeout(a *App, path string) time.Duration {
	switch routes.StripProjectAPIPrefix(path) {
	case "/api/coordinator/chief/wake":
		return max(longRunningWriteTimeout, coord.ChiefRecoveryBudget(a.coordination().CoordinatorEngine().ExecutionConfig()))
	case "/api/coordinator/journal/digest":
		return max(longRunningWriteTimeout, a.coordination().CoordinatorEngine().ExecutionConfig().ChiefExecutionTimeout()+15*time.Second)
	case "/api/coordinator/intake", "/api/coordinator/intake/enqueue":
		return synchronousIntakeJobBudget(a.coordination().CoordinatorEngine().ExecutionConfig().IntakeExecutionTimeout()) + 15*time.Second
	case "/api/git/merge", "/api/git/merge-batch":
		return mergeResponseTimeout(a)
	default:
		return longRunningWriteTimeout
	}
}

func mergeResponseTimeout(a *App) time.Duration {
	return max(longRunningWriteTimeout, a.mergeService().MergeOperationBudget()+15*time.Second)
}

func writeDeadlineMiddleware(a *App, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isLongRunningWriteRoute(r.Method, r.URL.Path) {
			var deadline time.Time
			if timeout := operationResponseTimeout(a, r.URL.Path); timeout > 0 {
				deadline = time.Now().Add(timeout)
			}
			_ = http.NewResponseController(w).SetWriteDeadline(deadline)
		}
		next.ServeHTTP(w, r)
	})
}

// Keep the Desk API source-compatible for callers that import these types.
type PrincipalRole = deskkit.PrincipalRole

// Principal keeps Desk principal helpers compatible with callers in package desk.
type Principal deskkit.Principal

func (p Principal) IsOperator() bool     { return deskkit.Principal(p).IsOperator() }
func (p Principal) IsAgent() bool        { return deskkit.Principal(p).IsAgent() }
func (p Principal) IsConnector() bool    { return deskkit.Principal(p).IsConnector() }
func (p Principal) CommandActor() string { return deskkit.Principal(p).CommandActor() }

const (
	RoleOperator  = deskkit.RoleOperator
	RoleAgent     = deskkit.RoleAgent
	RoleConnector = deskkit.RoleConnector
	RoleUnknown   = deskkit.RoleUnknown
)

func withPrincipal(ctx context.Context, p Principal) context.Context {
	return deskkit.WithPrincipal(ctx, deskkit.Principal(p))
}

func principalFromContext(ctx context.Context) Principal {
	return Principal(deskkit.PrincipalFromContext(ctx))
}

const operatorSessionCookieName = auth.OperatorSessionCookieName
const operatorTokenFileName = auth.OperatorTokenFileName

func credentials(a *App) *auth.Credentials {
	a.auth.EnsureAuth(a.authRoot)
	return &a.auth
}
func (a *App) OperatorToken() string  { return credentials(a).OperatorToken() }
func (a *App) ConnectorToken() string { return credentials(a).ConnectorToken() }
func (a *App) ResolvePrincipal(r *http.Request, host string) Principal {
	return Principal(credentials(a).ResolvePrincipal(r, host))
}
