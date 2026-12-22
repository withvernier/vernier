package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/routes"
)

var routePlaceholderRE = regexp.MustCompile(`\{[^}]+\}`)

func materializeRouteProbe(pattern string) string {
	return routePlaceholderRE.ReplaceAllString(pattern, "sample-id")
}

// TestEveryRegisteredAPIRouteHasExplicitACL enumerates every /api/* route
// registered on the real Huma OpenAPI spec, Chi router, and feature ServeMux
// and asserts that every single route has an explicit ACL entry in RouteRegistry.
func TestEveryRegisteredAPIRouteHasExplicitACL(t *testing.T) {
	const host = "127.0.0.1:8791"
	app := &App{project: "project"}
	defer app.Close()

	reg := newDeskRouteRegistry()
	r := chi.NewRouter()
	featureMux := http.NewServeMux()
	api := registerAPI(app, r, host)
	registerProjectRoutes(app, api, host)
	reg.ApplyRoutes(api, featureMux, app)
	r.Get("/api/events", func(w http.ResponseWriter, req *http.Request) { handleEvents(app, w, req) })
	r.Get("/api/coordinator/chief/stream", app.coordination().HandleCoordinatorChiefStream)
	r.Post("/api/rag/models/pull", handleRAGPullModel(app))

	checked := map[string]bool{}
	assertCovered := func(source, method, pattern string) {
		t.Helper()
		probe := materializeRouteProbe(pattern)
		allowed, matched := reg.Authorize(RoleOperator, method, probe)
		if !matched || !allowed {
			t.Errorf("%s route %s %s (probe %s) missing explicit ACL rule in RouteRegistry (matched=%v allowed=%v)",
				source, method, pattern, probe, matched, allowed)
		}
		checked[method+" "+pattern] = true
	}

	// 1. Every route in the real Huma OpenAPI spec.
	rawSpec, err := OpenAPISpecJSON()
	if err != nil {
		t.Fatalf("OpenAPISpecJSON: %v", err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		t.Fatalf("unmarshal OpenAPI spec: %v", err)
	}
	if len(spec.Paths) == 0 {
		t.Fatal("OpenAPI spec returned zero paths")
	}
	for p, methods := range spec.Paths {
		if !strings.HasPrefix(p, "/api/") {
			continue
		}
		for m := range methods {
			assertCovered("openapi", strings.ToUpper(m), p)
		}
	}

	// 2. Every /api/* route mounted on Chi (including Huma routes, OpenAPI docs, and raw Chi endpoints).
	if err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/") {
			return nil
		}
		assertCovered("chi", method, route)
		return nil
	}); err != nil {
		t.Fatalf("chi.Walk: %v", err)
	}

	// 3. Every feature ServeMux route must both be mounted on featureMux and covered by RouteRegistry ACL.
	muxRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/graph/http"},
		{http.MethodGet, "/api/metrics/otel"},
		{http.MethodPost, "/api/agent/friction"},
		{http.MethodGet, "/api/agent/friction"},
		{http.MethodGet, "/api/coordinator/friction"},
		{http.MethodPost, "/api/review-artifacts"},
		{http.MethodGet, "/api/review-artifacts"},
		{http.MethodGet, "/api/review-artifacts/42/content"},
		{http.MethodGet, "/api/rag/sources"},
		{http.MethodPost, "/api/rag/sources"},
		{http.MethodDelete, "/api/rag/sources/docs"},
		{http.MethodPost, "/api/rag/reindex"},
		{http.MethodGet, "/api/rag/search"},
		{http.MethodGet, "/api/rag/read"},
		{http.MethodPost, "/api/agent/research/search"},
		{http.MethodGet, "/api/agent/research/paper/arxiv:2401.00001"},
		{http.MethodGet, "/api/git/file"},
		{http.MethodGet, "/api/backup/export"},
		{http.MethodPost, "/api/backup/verify"},
		{http.MethodPost, "/api/backup/restore"},
	}
	for _, rt := range muxRoutes {
		req := httptest.NewRequest(rt.method, "http://"+host+rt.path, nil)
		_, pat := featureMux.Handler(req)
		if pat == "" {
			t.Errorf("featureMux missing expected route %s %s", rt.method, rt.path)
		}
		assertCovered("featureMux", rt.method, rt.path)
	}

	if len(checked) < 100 {
		t.Fatalf("expected >= 100 verified /api/* routes, got %d", len(checked))
	}
}

func TestRouteRegistryDenyByDefaultForAllRolesIncludingOperator(t *testing.T) {
	reg := newDeskRouteRegistry()
	unregistered := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/unknown"},
		{http.MethodPost, "/api/unknown"},
		{http.MethodDelete, "/api/state"},
		{http.MethodGet, "/api/git/merge"},
		{http.MethodGet, "/api/git/merge-batch"},
		{http.MethodGet, "/api/coordinator/does-not-exist"},
		{http.MethodPost, "/api/onboarding/does-not-exist"},
	}
	for _, tc := range unregistered {
		for _, role := range []PrincipalRole{RoleOperator, RoleAgent, RoleConnector, RoleUnknown} {
			if reg.CanAccess(role, tc.method, tc.path) {
				t.Errorf("unregistered %s %s must be denied for role=%s", tc.method, tc.path, role)
			}
		}
	}

	// Verify /api/git/{sha} sibling boundaries stay crisp.
	if !reg.CanAccess(RoleOperator, http.MethodGet, "/api/git/file") {
		t.Error("operator must be allowed GET /api/git/file")
	}
	if reg.CanAccess(RoleAgent, http.MethodGet, "/api/git/file") {
		t.Error("agent must be denied GET /api/git/file")
	}
	if !reg.CanAccess(RoleAgent, http.MethodGet, "/api/git/diff") {
		t.Error("agent must be allowed GET /api/git/diff")
	}
	if !reg.CanAccess(RoleAgent, http.MethodGet, "/api/git/deadbeef") {
		t.Error("agent must be allowed GET /api/git/{sha}")
	}
}

func TestProdAndHarnessShareAgentAllowedActionsAndSecurityHeaders(t *testing.T) {
	if len(agentAllowedActions) != len(harness.AgentAllowedActions) {
		t.Fatalf("agentAllowedActions drift: prod=%d harness=%d", len(agentAllowedActions), len(harness.AgentAllowedActions))
	}
	for k, v := range routes.AgentAllowedActions {
		if harness.AgentAllowedActions[k] != v {
			t.Errorf("harness.AgentAllowedActions[%q] = %v, want %v", k, harness.AgentAllowedActions[k], v)
		}
	}

	const host = "127.0.0.1:8791"
	app := &App{}
	defer app.Close()
	h := app.Handler(host)

	// Unauthenticated /api/unknown must still include CSP and X-VRN-UI-Version and fail closed with 403.
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/unknown", nil)
	req.Host = host
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("operator GET /api/unknown = %d, want 403 (deny-by-default)", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("missing CSP header: %q", rec.Header().Get("Content-Security-Policy"))
	}
	if rec.Header().Get("X-VRN-UI-Version") != uiVersion {
		t.Fatalf("X-VRN-UI-Version = %q, want %q", rec.Header().Get("X-VRN-UI-Version"), uiVersion)
	}
}
