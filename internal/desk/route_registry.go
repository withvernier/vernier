package desk

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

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
		mux.HandleFunc("GET "+httpRegistryPath, func(w http.ResponseWriter, r *http.Request) { handleHTTPRegistry(a, w, r) })
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: httpRegistryPath, AllowedRoles: []PrincipalRole{RoleOperator}})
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

// Principal keeps canAccessAPI and the route registry local to the HTTP host.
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

func (p Principal) canAccessAPI(method, path string) bool {
	if strings.HasPrefix(path, "/api/coordinator") {
		return p.Role == RoleOperator
	}
	if path == "/api/ingest" {
		return p.Role == RoleOperator || p.Role == RoleConnector
	}
	if path == "/api/rag/models/pull" {
		return p.Role == RoleOperator
	}
	if allowed, matched := defaultRouteRegistry.Authorize(p.Role, method, path); matched {
		return allowed
	}
	if p.Role == RoleOperator {
		return true
	}
	if p.Role != RoleAgent {
		return false
	}
	// Agent role: strict route allowlist.
	switch {
	case path == "/api/revision" && method == http.MethodGet:
		return true
	case path == "/api/openapi.json" && method == http.MethodGet:
		return true
	case path == "/api/state" && method == http.MethodGet:
		return true
	case path == "/api/day" && method == http.MethodGet:
		return true
	case path == "/api/events" && method == http.MethodGet:
		return true
	case path == "/api/action" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/commands/") && method == http.MethodGet:
		return true
	case (path == "/api/search" || path == "/api/find") && method == http.MethodPost:
		return true
	case (path == "/api/knowledge" || path == "/api/knowledge/doc") && method == http.MethodGet:
		return true
	case strings.HasPrefix(path, "/api/plan-diff/") && method == http.MethodGet:
		return true
	case strings.HasPrefix(path, "/api/git/") && path != "/api/git/merge" && path != "/api/git/merge-batch" && method == http.MethodGet:
		return true
	case (path == "/api/check-write" || path == "/api/check-outcome" || path == "/api/plan-check") && method == http.MethodPost:
		return true
	case path == "/api/zones" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case path == "/api/blobs" && method == http.MethodPost:
		return true
	case strings.HasPrefix(path, "/api/blobs/") && method == http.MethodGet:
		return true
	case path == "/api/telemetry" && (method == http.MethodGet || method == http.MethodPost):
		return true
	case strings.HasPrefix(path, "/api/claims") && method == http.MethodGet:
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/intake" || isSingleSubpath(path, "/api/agent/coordinator/intake/")):
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/fleet/status" || isSingleSubpath(path, "/api/agent/coordinator/fleet/logs/")):
		return true
	case method == http.MethodGet && (path == "/api/agent/coordinator/journal" || isSingleSubpath(path, "/api/agent/coordinator/journal/")):
		return true
	case method == http.MethodGet && path == "/api/agent/merge-checks":
		return true
	default:
		return false
	}
}

func isSingleSubpath(path, prefix string) bool {
	rest, ok := strings.CutPrefix(path, prefix)
	return ok && rest != "" && !strings.Contains(rest, "/")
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
