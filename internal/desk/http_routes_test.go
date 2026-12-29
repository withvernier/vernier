package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestScalarRevisionAndProblemJSON(t *testing.T) {
	requireDeskPostgres(t)
	if _, err := exec.LookPath("pg_config"); err != nil {
		t.Skip("pg_config unavailable")
	}
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	root := newTempDeskDir(t, "ctx-rev-")
	a, err := Open(t.Context(), root, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	h := a.Handler(testHost)

	// GET /api/revision returns bare JSON integer scalar.
	req := httptest.NewRequest(http.MethodGet, origin+"/api/revision", nil)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/revision HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Body.String()) != "1" {
		t.Fatalf("expected scalar JSON integer 1, got %q", rec.Body.String())
	}
	var rev int64
	if err := json.Unmarshal(rec.Body.Bytes(), &rev); err != nil || rev != 1 {
		t.Fatalf("unmarshal scalar rev: rev=%d err=%v", rev, err)
	}

	// Stale POST /api/action returns 409 application/problem+json.
	staleReq := httptest.NewRequest(http.MethodPost, origin+"/api/action", strings.NewReader(`{"action":"create","title":"x","rev":999}`))
	staleReq.Host = testHost
	staleReq.Header.Set("X-VRN-Desk", "1")
	staleReq.Header.Set("Origin", origin)
	staleReq.Header.Set("Content-Type", "application/json")
	attachOperatorSession(staleReq, h, testHost)
	staleRec := httptest.NewRecorder()
	h.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusConflict || !strings.Contains(staleRec.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("stale action = HTTP %d ct=%q body=%s", staleRec.Code, staleRec.Header().Get("Content-Type"), staleRec.Body.String())
	}
	var prob struct {
		Status int    `json:"status"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(staleRec.Body.Bytes(), &prob); err != nil || prob.Status != http.StatusConflict || prob.Detail != stale.Error() {
		t.Fatalf("unexpected problem+json body: %s (err=%v)", staleRec.Body.String(), err)
	}
}

func TestUIVersionOnAPIResponses(t *testing.T) {
	h := (&App{}).Handler(testHost)
	for _, path := range []string{"/api/openapi.json", "/api/unknown"} {
		req := httptest.NewRequest(http.MethodGet, origin+path, nil)
		req.Header.Set("X-VRN-Desk", "1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get("X-VRN-UI-Version"); got == "" || got != uiVersion {
			t.Fatalf("%s: UI version %q, want %q", path, got, uiVersion)
		}
	}
}

func TestHTTPLiveUIDir(t *testing.T) {
	dir := t.TempDir()
	indexPath := dir + "/index.html"
	assetPath := dir + "/live.js"
	if err := os.WriteFile(indexPath, []byte("<!doctype html><title>v1</title>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assetPath, []byte("console.log('v1');"), 0600); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	app.SetUIDir(dir)
	h := app.Handler(testHost)

	checkGET := func(path, wantBody string, wantCookie bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, origin+path, nil)
		req.Host = testHost
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s HTTP %d: %s", path, rec.Code, rec.Body.String())
		}
		if rec.Body.String() != wantBody {
			t.Fatalf("GET %s body=%q, want %q", path, rec.Body.String(), wantBody)
		}
		if rec.Header().Get("Cache-Control") != "no-store" ||
			rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			rec.Header().Get("Referrer-Policy") != "no-referrer" ||
			!strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
			t.Fatalf("GET %s missing security headers: %v", path, rec.Header())
		}
		if wantCookie {
			var found bool
			for _, ck := range rec.Result().Cookies() {
				if ck.Name == operatorSessionCookieName && ck.Value != "" {
					found = true
				}
			}
			if !found {
				t.Fatalf("GET %s did not issue %s cookie", path, operatorSessionCookieName)
			}
		}
	}

	checkGET("/", "<!doctype html><title>v1</title>", true)
	checkGET("/live.js", "console.log('v1');", false)

	// Update files on disk and verify the existing handler immediately serves updated contents.
	if err := os.WriteFile(indexPath, []byte("<!doctype html><title>v2</title>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assetPath, []byte("console.log('v2');"), 0600); err != nil {
		t.Fatal(err)
	}

	checkGET("/", "<!doctype html><title>v2</title>", true)
	checkGET("/live.js", "console.log('v2');", false)
}

func TestOpenAPIIncludesMergeBatchAndDecideBatchRoutes(t *testing.T) {
	h := (&App{project: "demo"}).Handler(testHost)
	req := httptest.NewRequest(http.MethodGet, origin+"/api/openapi.json", nil)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/openapi.json HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var spec struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode openapi.json: %v", err)
	}
	for _, want := range []string{
		"/api/git/merge-batch",
		"/api/decisions/batch",
		"/api/graph/http",
		"/api/review-artifacts",
		"/api/agent/friction",
		"/api/coordinator/friction",
		"/api/auth/me",
		"/api/auth/logout",
		"/api/auth/tokens",
		"/api/auth/tokens/{id}",
		"/api/auth/members",
		"/api/auth/members/{actor_id}",
		"/api/auth/git-secrets",
		"/api/plugins",
		"/api/plugins/{id}",
		"/api/plugins/{id}/enable",
		"/api/plugins/{id}/disable",
		"/api/plugins/{id}/trust",
		"/api/plugins/{id}/test",
		"/api/plugins/{id}/config",
		"/api/plugins/{id}/secrets/{key}",
		"/api/plugins/{id}/tools",
		"/api/plugins/{id}/tools/call",
		"/api/plugins/{id}/sources",
		"/api/plugins/{id}/sources/fetch",
		"/api/agent/plugins/{id}/tools",
		"/api/agent/plugins/{id}/tools/call",
		"/api/agent/plugins/{id}/sources",
		"/api/agent/plugins/{id}/sources/fetch",
		"/api/rag/sources",
		"/api/rag/sources/{key}",
		"/api/rag/reindex",
		"/api/rag/search",
		"/api/rag/read",
		"/api/rag/models/pull",
		"/api/rag/ingest/docs",
		"/api/rag/ingest/docs/{key}/sync",
		"/api/rag/sync/docs",
		"/api/rag/ingest/packages",
		"/api/rag/ingest/folder",
		"/api/rag/ingest/plugin",
		"/api/agent/research/search",
		"/api/agent/research/paper/{id}",
		"/api/git/file",
		"/api/shared-context/brief",
		"/api/signals",
		"/api/signals/{id}/revisions",
	} {
		if _, ok := spec.Paths[want]; !ok {
			t.Errorf("openapi.json missing expected route %q", want)
		}
	}
}

func TestEmbeddedUIDistAndFallback(t *testing.T) {
	t.Run("placeholder_only_fallback", func(t *testing.T) {
		placeholderFS := fstest.MapFS{
			"ui/placeholder.txt": {Data: []byte("placeholder")},
		}
		if sub, ok := embeddedUIFS(placeholderFS); ok || sub != nil {
			t.Fatalf("expected embeddedUIFS=false without ui/dist/index.html, got ok=%v sub=%v", ok, sub)
		}
		h := serveUIHandler(nil)
		for _, path := range []string{"/", "/index.html"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, origin+path, nil))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("GET %s = HTTP %d ct=%q", path, rec.Code, rec.Header().Get("Content-Type"))
			}
			body := rec.Body.String()
			if !strings.Contains(body, "<title>Vernier</title>") || !strings.Contains(body, "make web-build") {
				t.Fatalf("GET %s missing fallback guidance: %q", path, body)
			}
		}
		recJS := httptest.NewRecorder()
		h.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, origin+"/app.js", nil))
		if recJS.Code != http.StatusNotFound {
			t.Fatalf("GET /app.js without built dist = HTTP %d, want 404", recJS.Code)
		}
	})

	t.Run("built_ui_dist", func(t *testing.T) {
		builtFS := fstest.MapFS{
			"ui/placeholder.txt":      {Data: []byte("placeholder")},
			"ui/dist/index.html":      {Data: []byte("<!doctype html><title>Vernier</title>")},
			"ui/dist/app.js":          {Data: []byte("console.log('desk');")},
			"ui/dist/assets/chunk.js": {Data: []byte("export const ok = 1;")},
		}
		sub, ok := embeddedUIFS(builtFS)
		if !ok || sub == nil {
			t.Fatal("expected embeddedUIFS=true when ui/dist/index.html exists")
		}
		h := serveUIHandler(sub)

		recRoot := httptest.NewRecorder()
		h.ServeHTTP(recRoot, httptest.NewRequest(http.MethodGet, origin+"/", nil))
		if recRoot.Code != http.StatusOK || !strings.Contains(recRoot.Body.String(), "<title>Vernier</title>") {
			t.Fatalf("GET / = HTTP %d body=%q", recRoot.Code, recRoot.Body.String())
		}

		recJS := httptest.NewRecorder()
		h.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, origin+"/app.js", nil))
		if recJS.Code != http.StatusOK || !strings.Contains(recJS.Header().Get("Content-Type"), "javascript") {
			t.Fatalf("GET /app.js = HTTP %d ct=%q", recJS.Code, recJS.Header().Get("Content-Type"))
		}

		recPlaceholder := httptest.NewRecorder()
		h.ServeHTTP(recPlaceholder, httptest.NewRequest(http.MethodGet, origin+"/placeholder.txt", nil))
		if recPlaceholder.Code != http.StatusNotFound {
			t.Fatalf("GET /placeholder.txt must not be exposed from ui/dist, got HTTP %d", recPlaceholder.Code)
		}
	})
}

func TestServeUISPAFallbackAndMissingAssets(t *testing.T) {
	const indexBody = "<!doctype html><title>Vernier SPA</title>"
	uiFS := fstest.MapFS{
		"index.html":      {Data: []byte(indexBody)},
		"app.js":          {Data: []byte("console.log('ok');")},
		"assets/chunk.js": {Data: []byte("export const x = 1;")},
	}
	h := serveUIHandler(uiFS)

	t.Run("unknown_html_navigation_serves_index_html", func(t *testing.T) {
		for _, p := range []string{"/tasks/VRN-426", "/knowledge/adr/0021", "/deep/spa/route"} {
			req := httptest.NewRequest(http.MethodGet, origin+p, nil)
			req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = HTTP %d, want 200", p, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Fatalf("GET %s Content-Type = %q, want text/html; charset=utf-8", p, got)
			}
			if rec.Body.String() != indexBody {
				t.Fatalf("GET %s body = %q, want %q", p, rec.Body.String(), indexBody)
			}
		}
	})

	t.Run("missing_assets_and_reserved_paths_return_404", func(t *testing.T) {
		cases := []struct {
			method string
			path   string
			accept string
		}{
			{http.MethodGet, "/missing.js", "text/html"},
			{http.MethodGet, "/assets/nope.js", "text/html"},
			{http.MethodGet, "/assets/nope", "text/html"},
			{http.MethodGet, "/assets/", "text/html"},
			{http.MethodGet, "/foo.css", "text/html"},
			{http.MethodGet, "/logo.svg", "text/html"},
			{http.MethodGet, "/data.json", "text/html"},
			{http.MethodGet, "/docs/guide.md", "text/html"},
			{http.MethodGet, "/api/unknown", "text/html"},
			{http.MethodGet, "/files/unknown", "text/html"},
			{http.MethodGet, "/tasks/VRN-426", "application/json"},
			{http.MethodGet, "/tasks/VRN-426", ""},
			{http.MethodPost, "/tasks/VRN-426", "text/html"},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(tc.method, origin+tc.path, nil)
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s (Accept=%q) = HTTP %d, want 404", tc.method, tc.path, tc.accept, rec.Code)
			}
		}
	})

	t.Run("existing_assets_still_served", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, origin+"/assets/chunk.js", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "export const x = 1;") {
			t.Fatalf("GET /assets/chunk.js = HTTP %d body=%q", rec.Code, rec.Body.String())
		}
	})
}

func TestHTTPRegistryEndpoint(t *testing.T) {
	routeReg := newDeskRouteRegistry()
	for _, role := range []PrincipalRole{RoleAgent, RoleOperator} {
		allowed, matched := routeReg.Authorize(role, http.MethodGet, httpRegistryPath)
		if !matched || allowed != (role == RoleOperator) {
			t.Fatalf("role %v: matched %t allowed %t", role, matched, allowed)
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(root+"/api.ts", []byte("const app = Fastify(); app.get('/ready', ready)"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{project: "demo", repos: map[string]gitcheck.Repository{"demo": {Path: root}}}
	request := httptest.NewRequest(http.MethodGet, httpRegistryPath+"?dir=other", nil)
	w := httptest.NewRecorder()
	handleHTTPRegistry(a, w, request)
	var reg openspec.HTTPRegistry
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reg) != nil || len(reg.Routes) != 1 || reg.Routes[0].Path != "/ready" {
		t.Fatal(w.Code, w.Body.String())
	}
	a.project = "missing"
	w = httptest.NewRecorder()
	handleHTTPRegistry(a, w, request)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestLongRunningWriteRouteMatching(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodPost, "/api/coordinator/chief/wake", true},
		{http.MethodPost, "/api/coordinator/intake", true},
		{http.MethodPost, "/api/coordinator/intake/enqueue", true},
		{http.MethodPost, "/api/git/merge", true},
		{http.MethodPost, "/api/git/merge-batch", true},
		{http.MethodPost, "/api/coordinator/cards/42/decide", true},
		{http.MethodPost, "/p/proj-1/api/git/merge", true},
		{http.MethodPost, "/p/proj-1/api/git/merge-batch", true},
		{http.MethodPost, "/p/proj-1/api/coordinator/cards/99/decide", true},
		{http.MethodPost, "/p/proj-1/api/coordinator/chief/wake", true},
		{http.MethodGet, "/api/git/merge", false},
		{http.MethodGet, "/api/git/merge-batch", false},
		{http.MethodGet, "/api/state", false},
		{http.MethodPost, "/api/action", false},
		{http.MethodPost, "/api/check-write", false},
		{http.MethodPost, "/api/coordinator/cards//decide", false},
		{http.MethodPost, "/api/coordinator/cards/1/extra/decide", false},
		{http.MethodPost, "/p//api/git/merge", false},
	}
	for _, tc := range cases {
		if got := isLongRunningWriteRoute(tc.method, tc.path); got != tc.want {
			t.Errorf("isLongRunningWriteRoute(%q, %q) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestLongRunningWriteRouteMiddlewarePassesThrough(t *testing.T) {
	t.Parallel()
	called := false
	h := longRunningWriteDeadlineMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/git/merge", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !called || rec.Code != http.StatusOK {
		t.Fatalf("middleware failed: called=%v code=%d", called, rec.Code)
	}
}

func TestHTTPRoutesRAGPluginIngest(t *testing.T) {
	t.Parallel()

	rawSpec, err := OpenAPISpecJSON()
	if err != nil {
		t.Fatalf("OpenAPISpecJSON: %v", err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		t.Fatalf("unmarshal OpenAPI spec: %v", err)
	}
	const route = "/api/rag/ingest/plugin"
	postOp, ok := spec.Paths[route]["post"]
	if !ok || postOp.OperationID != "ingest-rag-plugin" {
		t.Fatalf("OpenAPI missing POST %s (ingest-rag-plugin): got %+v", route, spec.Paths[route])
	}
	for _, schema := range []string{"RAGPluginIngestRequest", "RAGPluginIngestResponse"} {
		if _, ok := spec.Components.Schemas[schema]; !ok {
			t.Errorf("OpenAPI missing component schema %q", schema)
		}
	}

	reg := newDeskRouteRegistry()
	for _, role := range []PrincipalRole{RoleOperator, RoleAgent, RoleConnector, RoleUnknown} {
		allowed, matched := reg.Authorize(role, http.MethodPost, route)
		want := role == RoleOperator
		if !matched || allowed != want {
			t.Errorf("local POST %s role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				route, role, matched, allowed, want)
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if reg.CanAccess(RoleOperator, method, route) {
			t.Errorf("unregistered %s %s must be denied for operator", method, route)
		}
	}

	remoteCases := []struct {
		name      string
		principal deskkit.Principal
		want      bool
	}{
		{"admin", deskkit.Principal{Role: RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true},
		{"maintainer", deskkit.Principal{Role: RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, false},
		{"member", deskkit.Principal{Role: RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, false},
		{"viewer", deskkit.Principal{Role: RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, false},
		{"operator-no-role", deskkit.Principal{Role: RoleOperator, ActorID: "usr:none"}, false},
		{"agent", deskkit.Principal{Role: RoleAgent, ID: "agent:tok"}, false},
		{"connector", deskkit.Principal{Role: RoleConnector, ID: "conn:tok"}, false},
	}
	for _, tc := range remoteCases {
		allowed, matched := reg.AuthorizePrincipal(tc.principal, http.MethodPost, route, true)
		if !matched || allowed != tc.want {
			t.Errorf("remote POST %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				route, tc.name, matched, allowed, tc.want)
		}
	}
}
