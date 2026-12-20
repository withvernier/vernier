package coordination_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

func TestPrincipalCanAccessMergeBatchAndDecideBatch(t *testing.T) {
	t.Parallel()
	allowedRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/git/merge-batch"},
		{http.MethodPost, "/api/decisions/batch"},
	}
	for _, rt := range allowedRoutes {
		if !(Principal{Role: RoleOperator}).canAccessAPI(rt.method, rt.path) {
			t.Errorf("operator must be allowed %s %s", rt.method, rt.path)
		}
		for _, role := range []PrincipalRole{RoleAgent, RoleConnector, RoleUnknown} {
			if (Principal{Role: role}).canAccessAPI(rt.method, rt.path) {
				t.Errorf("role=%s must be denied %s %s", role, rt.method, rt.path)
			}
		}
	}
	for _, role := range []PrincipalRole{RoleOperator, RoleAgent, RoleConnector, RoleUnknown} {
		if (Principal{Role: role}).canAccessAPI(http.MethodGet, "/api/git/merge-batch") {
			t.Errorf("role=%s must be denied unregistered GET /api/git/merge-batch", role)
		}
	}
}

func TestAgentForbiddenOnMergeBatchAndDecideBatchHTTP(t *testing.T) {
	requireDeskPostgres(t)
	dir, err := os.MkdirTemp("/tmp", "ctx-principal-batch-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer app.Close()
	app.project = "test-batch-project"

	const host = "127.0.0.1:8791"
	handler := app.Handler(host)

	post := func(path, actor, bearer string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, bytes.NewReader(raw))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if actor != "" {
			req.Header.Set("X-VRN-Actor", actor)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	cases := []struct {
		name    string
		path    string
		payload map[string]any
	}{
		{
			name: "merge-batch",
			path: "/api/git/merge-batch",
			payload: map[string]any{
				"rev":        1,
				"repo":       "test-batch-project",
				"target":     "main",
				"targetHead": strings.Repeat("a", 40),
				"sources":    []string{"feat/one"},
				"confirm_l4": true,
			},
		},
		{
			name: "decisions-batch",
			path: "/api/decisions/batch",
			payload: map[string]any{
				"rev": 1,
				"decisions": []map[string]any{
					{"id": 1, "verdict": "approve"},
				},
			},
		},
	}

	for _, tc := range cases {
		for _, caller := range []struct {
			label  string
			actor  string
			bearer string
		}{
			{"agent", "agent", ""},
			{"agent-uppercase", "Agent", ""},
			{"spoofed-operator", "operator", ""},
			{"unauthenticated", "", ""},
			{"connector-token", "", app.ConnectorToken()},
		} {
			rec := post(tc.path, caller.actor, caller.bearer, tc.payload)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s (%s): expected 403, got %d body=%s", tc.name, caller.label, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
				t.Fatalf("%s (%s): expected application/problem+json, got %q", tc.name, caller.label, ct)
			}
		}
	}
}

func TestRunnerRoutesStrictlyOperatorOnly(t *testing.T) {
	requireDeskPostgres(t)
	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/runners"},
		{http.MethodPost, "/api/runners/launch"},
		{http.MethodPost, "/api/runners/run-1/stop"},
	}
	for _, rt := range routes {
		if !(Principal{Role: RoleOperator}).canAccessAPI(rt.method, rt.path) {
			t.Errorf("operator must be allowed %s %s", rt.method, rt.path)
		}
		for _, role := range []PrincipalRole{RoleAgent, RoleConnector, RoleUnknown} {
			if (Principal{Role: role}).canAccessAPI(rt.method, rt.path) {
				t.Errorf("role=%s must be denied %s %s", role, rt.method, rt.path)
			}
		}
	}

	dir, err := os.MkdirTemp("/tmp", "ctx-principal-runner-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer app.Close()
	app.project = "test-runner-project"

	const host = "127.0.0.1:8791"
	handler := app.Handler(host)

	call := func(method, path, actor, bearer string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, "http://"+host+path, rdr)
		req.Host = host
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if actor != "" {
			req.Header.Set("X-VRN-Actor", actor)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	httpCases := []struct {
		method string
		path   string
		body   map[string]any
	}{
		{http.MethodGet, "/api/runners", nil},
		{http.MethodPost, "/api/runners/launch", map[string]any{"task": "VRN-1", "part": "R1", "preset": "agy"}},
		{http.MethodPost, "/api/runners/run-1/stop", nil},
	}
	callers := []struct {
		label  string
		actor  string
		bearer string
	}{
		{"agent", "agent", ""},
		{"agent-uppercase", "Agent", ""},
		{"spoofed-operator", "operator", ""},
		{"unauthenticated", "", ""},
		{"connector-token", "", app.ConnectorToken()},
	}
	for _, tc := range httpCases {
		for _, caller := range callers {
			rec := call(tc.method, tc.path, caller.actor, caller.bearer, tc.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s (%s): expected 403, got %d body=%s", tc.method, tc.path, caller.label, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
				t.Fatalf("%s %s (%s): expected application/problem+json, got %q", tc.method, tc.path, caller.label, ct)
			}
		}
	}

	// Operator bearer token succeeds on GET /api/runners.
	okRec := call(http.MethodGet, "/api/runners", "", app.OperatorToken(), nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/runners = %d body=%s", okRec.Code, okRec.Body.String())
	}
}

func TestCoordinatorRoutesStrictlyOperatorOnly(t *testing.T) {
	requireDeskPostgres(t)
	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/coordinator/status"},
		{http.MethodPost, "/api/coordinator/mode"},
		{http.MethodPost, "/api/coordinator/refresh"},
		{http.MethodPost, "/api/coordinator/stop-all"},
		{http.MethodPost, "/api/coordinator/dispatches/approve"},
		{http.MethodPost, "/api/coordinator/dispatches/skip"},
		{http.MethodPost, "/api/coordinator/dispatches/1/stop"},
		{http.MethodPost, "/api/coordinator/dispatches/1/retry"},
		{http.MethodGet, "/api/coordinator/dispatches/1/logs"},
		{http.MethodGet, "/api/coordinator/runners"},
		{http.MethodPut, "/api/coordinator/runners"},
		{http.MethodPost, "/api/coordinator/runners/codex/dry-run"},
	}
	for _, rt := range routes {
		if !(Principal{Role: RoleOperator}).canAccessAPI(rt.method, rt.path) {
			t.Errorf("operator must be allowed %s %s", rt.method, rt.path)
		}
		for _, role := range []PrincipalRole{RoleAgent, RoleConnector, RoleUnknown} {
			if (Principal{Role: role}).canAccessAPI(rt.method, rt.path) {
				t.Errorf("role=%s must be denied %s %s", role, rt.method, rt.path)
			}
		}
	}

	dir, err := os.MkdirTemp("/tmp", "ctx-principal-coord-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer app.Close()
	app.coordination().SetCoordinatorConfigDir(t.TempDir())

	const host = "127.0.0.1:8791"
	handler := app.Handler(host)

	call := func(method, path, actor, bearer string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, "http://"+host+path, rdr)
		req.Host = host
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if actor != "" {
			req.Header.Set("X-VRN-Actor", actor)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	httpCases := []struct {
		method string
		path   string
		body   map[string]any
	}{
		{http.MethodGet, "/api/coordinator/status", nil},
		{http.MethodPost, "/api/coordinator/mode", map[string]any{"mode": "armed"}},
		{http.MethodPost, "/api/coordinator/dispatches/approve", map[string]any{"ids": []int64{1}}},
		{http.MethodGet, "/api/coordinator/runners", nil},
		{http.MethodPut, "/api/coordinator/runners", map[string]any{"default_profile": "codex"}},
	}
	callers := []struct {
		label  string
		actor  string
		bearer string
	}{
		{"agent", "agent", ""},
		{"agent-uppercase", "Agent", ""},
		{"spoofed-operator", "operator", ""},
		{"unauthenticated", "", ""},
		{"connector-token", "", app.ConnectorToken()},
	}
	for _, tc := range httpCases {
		for _, caller := range callers {
			rec := call(tc.method, tc.path, caller.actor, caller.bearer, tc.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s (%s): expected 403, got %d body=%s", tc.method, tc.path, caller.label, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
				t.Fatalf("%s %s (%s): expected application/problem+json, got %q", tc.method, tc.path, caller.label, ct)
			}
		}
	}

	okRec := call(http.MethodGet, "/api/coordinator/status", "", app.OperatorToken(), nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/coordinator/status = %d body=%s", okRec.Code, okRec.Body.String())
	}
}

func TestAgentCoordinatorReadOnlyAllowlistAndOperatorBoundaries(t *testing.T) {
	t.Parallel()
	agentAllowed := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/agent/coordinator/intake"},
		{http.MethodGet, "/api/agent/coordinator/intake/42"},
		{http.MethodGet, "/api/agent/coordinator/fleet/status"},
		{http.MethodGet, "/api/agent/coordinator/fleet/logs/7"},
	}
	for _, rt := range agentAllowed {
		if !(Principal{Role: RoleAgent}).canAccessAPI(rt.method, rt.path) {
			t.Errorf("agent must be allowed read-only %s %s", rt.method, rt.path)
		}
		if !(Principal{Role: RoleOperator}).canAccessAPI(rt.method, rt.path) {
			t.Errorf("operator must be allowed %s %s", rt.method, rt.path)
		}
		for _, role := range []PrincipalRole{RoleConnector, RoleUnknown} {
			if (Principal{Role: role}).canAccessAPI(rt.method, rt.path) {
				t.Errorf("role=%s must be denied %s %s", role, rt.method, rt.path)
			}
		}
	}

	agentDenied := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/agent/coordinator/intake"},
		{http.MethodPost, "/api/agent/coordinator/intake/42"},
		{http.MethodDelete, "/api/agent/coordinator/intake/42"},
		{http.MethodGet, "/api/agent/coordinator/intake/42/raw"},
		{http.MethodPost, "/api/agent/coordinator/fleet/status"},
		{http.MethodPost, "/api/agent/coordinator/fleet/logs/7"},
		{http.MethodGet, "/api/agent/coordinator/fleet/logs/7/extra"},
		{http.MethodGet, "/api/coordinator/intake"},
		{http.MethodGet, "/api/coordinator/intake/42"},
		{http.MethodPost, "/api/coordinator/intake/enqueue"},
	}
	for _, rt := range agentDenied {
		if (Principal{Role: RoleAgent}).canAccessAPI(rt.method, rt.path) {
			t.Errorf("agent must be denied %s %s", rt.method, rt.path)
		}
	}
}

func TestOperatorSessionSecretSurvivesRestartWithout403(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const host = "127.0.0.1:8791"

	app1 := &App{authRoot: dir}
	tok1 := app1.OperatorToken()
	wantMac := hmac.New(sha256.New, []byte(tok1))
	wantMac.Write([]byte("vrn-session-secret-v1"))
	if !bytes.Equal(credentials(app1).SessionSecret(), wantMac.Sum(nil)) {
		t.Fatal("sessionSecret must equal HMAC-SHA256(operatorToken, vrn-session-secret-v1)")
	}

	// Issue operator session cookie on app1.
	w := httptest.NewRecorder()
	indexReq := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	indexReq.Host = host
	credentials(app1).IssueOperatorSessionCookie(w, indexReq, host)
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected operator session cookie to be set")
	}
	sessCookie := cookies[0]

	// Simulate restart: new App instance backed by the same dataDir keeps operator.token and sessionSecret.
	app2 := &App{authRoot: dir}
	if app2.OperatorToken() != tok1 {
		t.Fatalf("expected operator token persisted across restart")
	}
	apiReq := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/coordinator/status", nil)
	apiReq.Host = host
	apiReq.Header.Set("Sec-Fetch-Site", "same-origin")
	apiReq.Header.Set("X-VRN-Desk", "1")
	apiReq.AddCookie(sessCookie)
	if p := app2.ResolvePrincipal(apiReq, host); !p.IsOperator() {
		t.Fatalf("expected session cookie to survive restart as operator, got %+v", p)
	}

	// Rotating operator.token must immediately invalidate old session cookies.
	rotatedTok := auth.RandomHexToken(32)
	if err := pgops.WriteFileDurable(filepath.Join(dir, operatorTokenFileName), []byte(rotatedTok+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app3 := &App{authRoot: dir}
	if p := app3.ResolvePrincipal(apiReq, host); p.IsOperator() {
		t.Fatalf("expected rotated operator.token to invalidate old cookie, got %+v", p)
	}
}

func TestPrincipalSessionCookieIsolatedByPort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ host, want string }{
		{"127.0.0.1:8791", "ctx_operator_session_8791"},
		{"127.0.0.1:8793", "ctx_operator_session_8793"},
		{"[::1]:8792", "ctx_operator_session_8792"},
		{"127.0.0.1", "ctx_operator_session"},
		{"", "ctx_operator_session"},
		{"127.0.0.1:http", "ctx_operator_session"},
	} {
		if got := auth.OperatorSessionCookieNameForHost(tc.host); got != tc.want {
			t.Fatalf("operatorSessionCookieNameForHost(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}

	const host1, host2 = "127.0.0.1:8791", "127.0.0.1:8793"
	app1, app2 := &App{authRoot: t.TempDir()}, &App{authRoot: t.TempDir()}

	issue := func(app *App, host string) []*http.Cookie {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		req.Host = host
		credentials(app).IssueOperatorSessionCookie(w, req, host)
		return w.Result().Cookies()
	}
	findCookie := func(cookies []*http.Cookie, name string) *http.Cookie {
		for _, ck := range cookies {
			if ck.Name == name {
				return ck
			}
		}
		return nil
	}

	c1List, c2List := issue(app1, host1), issue(app2, host2)
	c1 := findCookie(c1List, "ctx_operator_session_8791")
	c2 := findCookie(c2List, "ctx_operator_session_8793")
	if c1 == nil || c1.Value == "" {
		t.Fatalf("expected ctx_operator_session_8791 cookie, got %+v", c1List)
	}
	if c2 == nil || c2.Value == "" {
		t.Fatalf("expected ctx_operator_session_8793 cookie, got %+v", c2List)
	}
	legacy1 := findCookie(c1List, operatorSessionCookieName)
	legacy2 := findCookie(c2List, operatorSessionCookieName)
	if legacy1 == nil || legacy2 == nil {
		t.Fatalf("expected legacy fallback cookies for compatibility")
	}

	makeAPIReq := func(host string, cookies ...*http.Cookie) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/state", nil)
		req.Host = host
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("X-VRN-Desk", "1")
		for _, ck := range cookies {
			if ck != nil {
				req.AddCookie(ck)
			}
		}
		return req
	}

	// Browser jar holds both port-scoped cookies plus legacy overwritten by :8793.
	if p := app1.ResolvePrincipal(makeAPIReq(host1, c1, c2, legacy2), host1); !p.IsOperator() {
		t.Fatalf("host1 must authenticate with its port-scoped cookie alongside host2 cookies, got %+v", p)
	}
	if p := app2.ResolvePrincipal(makeAPIReq(host2, c1, c2, legacy2), host2); !p.IsOperator() {
		t.Fatalf("host2 must authenticate with its port-scoped cookie alongside host1 cookies, got %+v", p)
	}

	// Cross-port cookies alone must be rejected even with same authRoot.
	if p := app1.ResolvePrincipal(makeAPIReq(host1, c2, legacy2), host1); p.IsOperator() {
		t.Fatalf("host2 cookies must be rejected on host1, got %+v", p)
	}
	if p := app2.ResolvePrincipal(makeAPIReq(host2, c1, legacy1), host2); p.IsOperator() {
		t.Fatalf("host1 cookies must be rejected on host2, got %+v", p)
	}
	shared := &App{authRoot: t.TempDir()}
	sharedC2 := findCookie(issue(shared, host2), "ctx_operator_session_8793")
	if p := shared.ResolvePrincipal(makeAPIReq(host1, sharedC2), host1); p.IsOperator() {
		t.Fatalf("same-secret host2 cookie must be rejected on host1, got %+v", p)
	}

	// Legacy cookie alone still authenticates its own host for backwards compatibility.
	if p := app1.ResolvePrincipal(makeAPIReq(host1, legacy1), host1); !p.IsOperator() {
		t.Fatalf("legacy cookie for host1 must remain accepted, got %+v", p)
	}
}

type stubListenPortProvider struct{ port string }

func (s stubListenPortProvider) ListenPort() string { return s.port }

func TestCoordinatorChiefListenPortHelper(t *testing.T) {
	t.Parallel()
	if got := coordination.ExtractListenPort(stubListenPortProvider{port: "8793"}); got != "8793" {
		t.Fatalf("extractListenPort(8793) = %q, want 8793", got)
	}
	if got := coordination.ExtractListenPort(stubListenPortProvider{port: " 8795 "}); got != "8795" {
		t.Fatalf("extractListenPort(trimmed) = %q, want 8795", got)
	}
	for _, src := range []any{nil, struct{}{}, stubListenPortProvider{port: ""}, stubListenPortProvider{port: "   "}} {
		if got := coordination.ExtractListenPort(src); got != "" {
			t.Fatalf("extractListenPort(%#v) = %q, want empty", src, got)
		}
	}
	if got := (*coordination.ChiefEngine)(nil).ChiefListenPort(); got != "" {
		t.Fatalf("nil engine chiefListenPort() = %q, want empty", got)
	}
	app := &App{}
	if setter, ok := any(app).(interface{ SetListenPort(string) }); ok {
		setter.SetListenPort("8793")
		if got := app.coordination().ChiefEngine().ChiefListenPort(); got != "8793" {
			t.Fatalf("chiefListenPort() = %q, want 8793", got)
		}
	} else if got := (app.coordination().ChiefEngine()).ChiefListenPort(); got != "" {
		t.Fatalf("chiefListenPort() without ListenPort method = %q, want empty", got)
	}
}
