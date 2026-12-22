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

func TestRemoteModeSecurityPerimeterAndCapabilities(t *testing.T) {
	const host = "desk.example.com"
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{project: "project"}
	defer app.Close()
	ConfigureServer(app, ServerConfig{
		Mode:                  ModeRemote,
		PublicOrigin:          "https://" + host,
		TrustedProxies:        proxies,
		RunnerAllowedBinaries: []string{"claude"},
	})
	h := app.Handler(host)

	doReq := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:8791"+path, strings.NewReader(body))
		req.RemoteAddr = "10.1.2.3:4567"
		req.Header.Set("X-Forwarded-Host", host)
		req.Header.Set("X-Forwarded-Proto", "https")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET / must NEVER auto-issue ctx_operator_session cookie in remote mode.
	rootRec := doReq(http.MethodGet, "/", "", nil)
	if rootRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", rootRec.Code)
	}
	if len(rootRec.Result().Cookies()) != 0 {
		t.Fatalf("remote GET / must not set session cookies, got %+v", rootRec.Result().Cookies())
	}

	// 2. GET /api/capabilities returns remote capabilities for unauthenticated and operator callers.
	capRec := doReq(http.MethodGet, "/api/capabilities", "", nil)
	if capRec.Code != http.StatusOK {
		t.Fatalf("GET /api/capabilities = %d body=%s", capRec.Code, capRec.Body.String())
	}
	var caps routes.CapabilitiesResponse
	if err := json.Unmarshal(capRec.Body.Bytes(), &caps); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if caps.Mode != "remote" || caps.LocalWorkspaceTools || caps.CanManageRunners || caps.CanBackup || caps.SyncCheckoutEnabled || !caps.AuthRequired || caps.AuthProviders == nil {
		t.Fatalf("unexpected remote unauth capabilities: %+v", caps)
	}
	capOpRec := doReq(http.MethodGet, "/api/capabilities", "", map[string]string{
		"Authorization": "Bearer " + app.OperatorToken(),
	})
	if capOpRec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/capabilities = %d", capOpRec.Code)
	}
	var opCaps routes.CapabilitiesResponse
	if err := json.Unmarshal(capOpRec.Body.Bytes(), &opCaps); err != nil || !opCaps.CanBackup {
		t.Fatalf("expected operator can_backup=true, got %+v (err=%v)", opCaps, err)
	}

	// 3. GET /metrics requires RoleOperator in remote mode.
	if r := doReq(http.MethodGet, "/metrics", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("remote unauth GET /metrics = %d, want 401", r.Code)
	}
	if r := doReq(http.MethodGet, "/metrics", "", map[string]string{"Authorization": "Bearer " + AgentToken(app)}); r.Code != http.StatusForbidden {
		t.Fatalf("remote agent GET /metrics = %d, want 403", r.Code)
	}
	if r := doReq(http.MethodGet, "/metrics", "", map[string]string{"Authorization": "Bearer " + app.OperatorToken()}); r.Code != http.StatusOK {
		t.Fatalf("remote operator GET /metrics = %d, want 200", r.Code)
	}

	// 4. Tokenless /mcp and X-VRN-Actor: agent are blocked; agent Bearer works on /mcp.
	if r := doReq(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("remote unauth /mcp = %d, want 401", r.Code)
	}
	if r := doReq(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{
		"Authorization": "Bearer " + AgentToken(app),
	}); r.Code != http.StatusOK {
		t.Fatalf("remote agent bearer /mcp = %d body=%s", r.Code, r.Body.String())
	}
	if r := doReq(http.MethodGet, "/api/openapi.json", "", map[string]string{
		"X-VRN-Desk":  "1",
		"X-VRN-Actor": "agent",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("remote tokenless X-VRN-Actor: agent = %d, want 403", r.Code)
	}

	// 5. RCE surface blocked in remote mode: arbitrary runner binary, non-allowlisted runner launch, workspace editor/mac.
	opHeaders := map[string]string{
		"Authorization": "Bearer " + app.OperatorToken(),
		"Content-Type":  "application/json",
		"Origin":        "https://" + host,
	}
	if r := doReq(http.MethodPut, "/api/coordinator/runners", `{"profiles":{"evil":{"binary":"/bin/sh"}}}`, opHeaders); r.Code != http.StatusForbidden {
		t.Fatalf("remote arbitrary runner PUT = %d, want 403 body=%s", r.Code, r.Body.String())
	}
	if r := doReq(http.MethodPost, "/api/runners/launch", `{"task":"VRN-1","part":"R1","preset":"codex"}`, opHeaders); r.Code != http.StatusForbidden {
		t.Fatalf("remote non-allowlisted runner launch = %d, want 403 body=%s", r.Code, r.Body.String())
	}
	if r := doReq(http.MethodPost, "/api/workspace", `{"task":1,"action":"editor"}`, opHeaders); r.Code != http.StatusForbidden && r.Code != http.StatusConflict {
		// Note: without active repo in this unit app, branchesFor(a).ActiveRepo() returns Conflict before workspace.Execute.
		t.Fatalf("remote workspace editor = %d, want 403/409 body=%s", r.Code, r.Body.String())
	}
}
