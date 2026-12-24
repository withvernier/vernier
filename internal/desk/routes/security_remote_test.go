package routes

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"vernier/internal/desk/deskkit"
)

func TestTrustedProxyHeadersResolution(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/api/state", nil)
	req.RemoteAddr = "10.1.2.3:12345"
	req.Header.Set("X-Forwarded-Host", "desk.example.com, internal.local")
	req.Header.Set("X-Forwarded-Proto", "https, http")
	req.Header.Set("X-Forwarded-For", "198.51.100.7, 10.1.2.3")
	eff := ResolveEffectiveRequest(req, trusted)
	if !eff.FromTrustedProxy || eff.Host != "desk.example.com" || eff.Proto != "https" || eff.ClientIP != "198.51.100.7" {
		t.Fatalf("unexpected trusted proxy resolution: %+v", eff)
	}

	untrusted := req.Clone(t.Context())
	untrusted.RemoteAddr = "203.0.113.55:12345"
	effUntrusted := ResolveEffectiveRequest(untrusted, trusted)
	if effUntrusted.FromTrustedProxy || effUntrusted.Host != "127.0.0.1:8791" || effUntrusted.Proto != "http" || effUntrusted.ClientIP != "203.0.113.55" {
		t.Fatalf("untrusted X-Forwarded-* headers must be ignored: %+v", effUntrusted)
	}
}

func newRemoteTestSecurityHandler() http.Handler {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	resolve := func(r *http.Request, _ string) deskkit.Principal {
		switch r.Header.Get("Authorization") {
		case "Bearer op-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:token"}
		case "Bearer ag-tok":
			return deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}
		case "Bearer cn-tok":
			return deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}
		}
		if r.Header.Get("X-Test-Session") == "operator" {
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:session"}
		}
		return deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}
	}
	mw := SecurityMiddleware(SecurityOptions{
		Host:             "desk.example.com",
		Mode:             "remote",
		PublicOrigin:     "https://desk.example.com",
		TrustedProxies:   trusted,
		ResolvePrincipal: resolve,
		AllowMCP:         true,
		RequireMergeSameOrigin: func(r *http.Request) bool {
			return r.Method == http.MethodPost && r.URL.Path == "/api/git/merge"
		},
		CanAccess: func(p deskkit.Principal, method, path string) bool {
			return DefaultACLRegistry().CanAccess(p.Role, method, path)
		},
	})
	return mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
}

func invokeRemoteHandler(h http.Handler, method, path, remoteAddr string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:8791"+path, strings.NewReader(`{}`))
	req.RemoteAddr = remoteAddr
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSecurityMiddlewareRemoteHTTPSProxyAndMerge(t *testing.T) {
	h := newRemoteTestSecurityHandler()

	// Trusted proxy with HTTPS origin succeeds for operator Bearer.
	if r := invokeRemoteHandler(h, http.MethodPost, "/api/action", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com", "X-Forwarded-Proto": "https",
		"Origin": "https://desk.example.com", "Authorization": "Bearer op-tok",
	}); r.Code != http.StatusOK {
		t.Fatalf("trusted HTTPS POST /api/action = %d, want 200", r.Code)
	}

	// Untrusted proxy spoofing X-Forwarded-Host is rejected.
	if r := invokeRemoteHandler(h, http.MethodGet, "/api/state", "198.51.100.10:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com", "Authorization": "Bearer op-tok",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("untrusted X-Forwarded-Host = %d, want 403", r.Code)
	}

	// Wrong scheme Origin (http:// instead of https://) is rejected.
	if r := invokeRemoteHandler(h, http.MethodPost, "/api/action", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com", "Origin": "http://desk.example.com", "Authorization": "Bearer op-tok",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("http Origin against https PublicOrigin = %d, want 403", r.Code)
	}

	// RequireMergeSameOrigin: remote operator Bearer allowed without Sec-Fetch-Site.
	if r := invokeRemoteHandler(h, http.MethodPost, "/api/git/merge", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com", "Content-Type": "application/json", "Authorization": "Bearer op-tok",
	}); r.Code != http.StatusOK {
		t.Fatalf("remote operator Bearer merge = %d, want 200", r.Code)
	}

	// RequireMergeSameOrigin: cookie session without Sec-Fetch-Site: same-origin stays rejected.
	if r := invokeRemoteHandler(h, http.MethodPost, "/api/git/merge", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com", "Origin": "https://desk.example.com",
		"X-VRN-Desk": "1", "Content-Type": "application/json", "X-Test-Session": "operator",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("remote cookie merge without Sec-Fetch-Site = %d, want 403", r.Code)
	}

	// RequireMergeSameOrigin: cookie session WITH Sec-Fetch-Site: same-origin succeeds.
	if r := invokeRemoteHandler(h, http.MethodPost, "/api/git/merge", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com", "Origin": "https://desk.example.com",
		"Sec-Fetch-Site": "same-origin", "X-VRN-Desk": "1", "Content-Type": "application/json", "X-Test-Session": "operator",
	}); r.Code != http.StatusOK {
		t.Fatalf("remote cookie merge with Sec-Fetch-Site: same-origin = %d, want 200", r.Code)
	}
}

func TestSecurityMiddlewareRemoteMCPMetricsAndCapabilities(t *testing.T) {
	h := newRemoteTestSecurityHandler()

	// /mcp in remote mode: unauthenticated -> 401, connector -> 403, agent -> 200.
	if r := invokeRemoteHandler(h, http.MethodPost, "/mcp", "10.0.0.2:9000", map[string]string{"X-Forwarded-Host": "desk.example.com"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("remote unauth /mcp = %d, want 401", r.Code)
	}
	if r := invokeRemoteHandler(h, http.MethodPost, "/mcp", "10.0.0.2:9000", map[string]string{"X-Forwarded-Host": "desk.example.com", "Authorization": "Bearer cn-tok"}); r.Code != http.StatusForbidden {
		t.Fatalf("remote connector /mcp = %d, want 403", r.Code)
	}
	if r := invokeRemoteHandler(h, http.MethodPost, "/mcp", "10.0.0.2:9000", map[string]string{"X-Forwarded-Host": "desk.example.com", "Authorization": "Bearer ag-tok"}); r.Code != http.StatusOK {
		t.Fatalf("remote agent /mcp = %d, want 200", r.Code)
	}

	// /metrics in remote mode: unauthenticated -> 401, agent -> 403, operator -> 200.
	if r := invokeRemoteHandler(h, http.MethodGet, "/metrics", "10.0.0.2:9000", map[string]string{"X-Forwarded-Host": "desk.example.com"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("remote unauth /metrics = %d, want 401", r.Code)
	}
	if r := invokeRemoteHandler(h, http.MethodGet, "/metrics", "10.0.0.2:9000", map[string]string{"X-Forwarded-Host": "desk.example.com", "Authorization": "Bearer ag-tok"}); r.Code != http.StatusForbidden {
		t.Fatalf("remote agent /metrics = %d, want 403", r.Code)
	}
	if r := invokeRemoteHandler(h, http.MethodGet, "/metrics", "10.0.0.2:9000", map[string]string{"X-Forwarded-Host": "desk.example.com", "Authorization": "Bearer op-tok"}); r.Code != http.StatusOK {
		t.Fatalf("remote operator /metrics = %d, want 200", r.Code)
	}

	// GET /api/capabilities is readable unauthenticated, but blocks cross-site.
	if r := invokeRemoteHandler(h, http.MethodGet, "/api/capabilities", "10.0.0.2:9000", map[string]string{"X-Forwarded-Host": "desk.example.com"}); r.Code != http.StatusOK {
		t.Fatalf("remote unauth /api/capabilities = %d, want 200", r.Code)
	}
	if r := invokeRemoteHandler(h, http.MethodGet, "/api/capabilities", "10.0.0.2:9000", map[string]string{"X-Forwarded-Host": "desk.example.com", "Sec-Fetch-Site": "cross-site"}); r.Code != http.StatusForbidden {
		t.Fatalf("cross-site /api/capabilities = %d, want 403", r.Code)
	}
}

func TestLongRunningWriteRoutesIncludeRAGReindexAndDryRun(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, "/api/rag/reindex", true},
		{http.MethodPost, "/p/demo/api/rag/reindex", true},
		{http.MethodPost, "/api/rag/sync/docs", true},
		{http.MethodPost, "/p/demo/api/rag/sync/docs", true},
		{http.MethodPost, "/api/coordinator/runners/codex/dry-run", true},
		{http.MethodPost, "/p/demo/api/coordinator/runners/codex/dry-run", true},
		{http.MethodGet, "/api/rag/reindex", false},
		{http.MethodGet, "/api/rag/sync/docs", false},
		{http.MethodPost, "/api/coordinator/runners//dry-run", false},
	} {
		if got := IsLongRunningWriteRoute(tc.method, tc.path); got != tc.want {
			t.Errorf("IsLongRunningWriteRoute(%q, %q) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestRemoteRBACRouteMatrixAndCapabilities(t *testing.T) {
	reg := DefaultACLRegistry()
	admin := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}
	maintainer := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}
	member := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:mem", ProjectRole: deskkit.ProjectRoleMember}
	viewer := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:view", ProjectRole: deskkit.ProjectRoleViewer}

	cases := []struct {
		method, path                          string
		adminOK, maintOK, memberOK, viewerOK bool
	}{
		// Admin-only routes
		{http.MethodGet, "/api/backup/export", true, false, false, false},
		{http.MethodPost, "/api/backup/restore", true, false, false, false},
		{http.MethodPut, "/api/coordinator/runners", true, false, false, false},
		{http.MethodPost, "/api/runners/launch", true, false, false, false},
		{http.MethodPost, "/api/rag/sources", true, false, false, false},
		{http.MethodPost, "/api/rag/sync/docs", true, false, false, false},
		{http.MethodPut, "/api/coordinator/autonomy", true, false, false, false},
		// Maintainer+ review/merge/PR routes
		{http.MethodPost, "/api/git/merge", true, true, false, false},
		{http.MethodPost, "/api/decisions/batch", true, true, false, false},
		{http.MethodPost, "/api/pr/publish", true, true, false, false},
		{http.MethodPost, "/api/coordinator/autonomy/override", true, true, false, false},
		// Member+ write routes
		{http.MethodPost, "/api/action", true, true, true, false},
		// Viewer+ read and self-auth routes
		{http.MethodGet, "/api/state", true, true, true, true},
		{http.MethodGet, "/api/auth/me", true, true, true, true},
		{http.MethodPost, "/api/auth/session", true, true, true, true},
		{http.MethodPost, "/api/auth/logout", true, true, true, true},
		{http.MethodPost, "/api/auth/tokens", true, true, true, true},
		{http.MethodGet, "/api/auth/git-secrets", true, true, true, true},
		{http.MethodPut, "/api/auth/git-secrets", true, true, true, true},
		{http.MethodDelete, "/api/auth/git-secrets", true, true, true, true},
		// Admin-only member management routes
		{http.MethodGet, "/api/auth/members", true, false, false, false},
		{http.MethodPost, "/api/auth/members", true, false, false, false},
		{http.MethodDelete, "/api/auth/members/usr:1", true, false, false, false},
	}

	for _, tc := range cases {
		for _, pair := range []struct {
			name string
			p    deskkit.Principal
			want bool
		}{
			{"admin", admin, tc.adminOK},
			{"maintainer", maintainer, tc.maintOK},
			{"member", member, tc.memberOK},
			{"viewer", viewer, tc.viewerOK},
		} {
			if got := reg.CanAccessPrincipal(pair.p, tc.method, tc.path, true); got != pair.want {
				t.Errorf("%s %s role=%s: got %v, want %v", tc.method, tc.path, pair.name, got, pair.want)
			}
		}
		// Local mode preserves full RoleOperator access regardless of remote RBAC levels.
		if !reg.CanAccessPrincipal(deskkit.Principal{Role: deskkit.RoleOperator}, tc.method, tc.path, false) {
			t.Errorf("local operator must be allowed %s %s", tc.method, tc.path)
		}
	}

	// Capabilities reflect configured auth_providers, token_login_enabled, can_manage_rag, project_prefix and can_admin.
	policy := ServerPolicy{Mode: "remote", ProjectPrefix: "/p/proj-1", AuthProviders: []string{"github", "gitlab", "gitea"}}
	adminCaps := BuildCapabilities(policy, admin)
	if !adminCaps.CanAdmin || !adminCaps.CanBackup || !adminCaps.CanManageRAG || !adminCaps.TokenLoginEnabled || adminCaps.ProjectPrefix != "/p/proj-1" || len(adminCaps.AuthProviders) != 3 {
		t.Fatalf("unexpected admin capabilities: %+v", adminCaps)
	}
	if adminCaps.AuthProviders[0] != (AuthProviderInfo{ID: "github", Name: "GitHub", LoginURL: "/api/auth/login/github"}) ||
		adminCaps.AuthProviders[1] != (AuthProviderInfo{ID: "gitlab", Name: "GitLab", LoginURL: "/api/auth/login/gitlab"}) ||
		adminCaps.AuthProviders[2] != (AuthProviderInfo{ID: "gitea", Name: "Gitea", LoginURL: "/api/auth/login/gitea"}) {
		t.Fatalf("unexpected AuthProviderInfo list: %+v", adminCaps.AuthProviders)
	}
	maintCaps := BuildCapabilities(policy, maintainer)
	if maintCaps.CanAdmin || maintCaps.CanBackup || maintCaps.CanManageRAG || !maintCaps.TokenLoginEnabled || len(maintCaps.AuthProviders) != 3 {
		t.Fatalf("unexpected maintainer capabilities: %+v", maintCaps)
	}
	localCaps := BuildCapabilities(ServerPolicy{Mode: "local"}, deskkit.Principal{Role: deskkit.RoleOperator})
	if localCaps.Mode != "local" || localCaps.AuthRequired || localCaps.TokenLoginEnabled || !localCaps.CanAdmin || !localCaps.CanManageRAG {
		t.Fatalf("unexpected local capabilities: %+v", localCaps)
	}
}

func TestRemoteUnauth401LogoutSessionAndOAuthCallback(t *testing.T) {
	// Remote RoleUnknown on protected API routes gets 401 + WWW-Authenticate, while authenticated RBAC denial gets 403.
	h := newRemoteTestSecurityHandler()
	if r := invokeRemoteHandler(h, http.MethodGet, "/api/state", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com",
		"X-VRN-Desk":       "1",
	}); r.Code != http.StatusUnauthorized || r.Header().Get("WWW-Authenticate") != `Bearer realm="vernier"` {
		t.Fatalf("remote unauth GET /api/state = (%d, %q), want (401, Bearer realm=\"vernier\")", r.Code, r.Header().Get("WWW-Authenticate"))
	}
	if r := invokeRemoteHandler(h, http.MethodPost, "/api/git/merge", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com",
		"Origin":           "https://desk.example.com",
		"Content-Type":     "application/json",
		"Sec-Fetch-Site":   "same-origin",
		"Authorization":    "Bearer ag-tok",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("remote agent POST /api/git/merge = %d, want 403", r.Code)
	}
	// POST /api/auth/logout and POST /api/auth/session pass ACL even for RoleUnknown (expired cookie / JSON PAT).
	if r := invokeRemoteHandler(h, http.MethodPost, "/api/auth/logout", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com",
		"Origin":           "https://desk.example.com",
		"X-VRN-Desk":       "1",
	}); r.Code != http.StatusOK {
		t.Fatalf("remote unauth POST /api/auth/logout = %d, want 200", r.Code)
	}
	if r := invokeRemoteHandler(h, http.MethodPost, "/api/auth/session", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com",
		"Origin":           "https://desk.example.com",
		"X-VRN-Desk":       "1",
	}); r.Code != http.StatusOK {
		t.Fatalf("remote unauth POST /api/auth/session = %d, want 200 (delegated to handler)", r.Code)
	}

	// OAuth callback allows cross-site top-level navigation when Host matches, but still rejects wrong Host.
	if r := invokeRemoteHandler(h, http.MethodGet, "/api/auth/callback/github?code=abc&state=xyz", "10.0.0.2:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com",
		"Sec-Fetch-Site":   "cross-site",
	}); r.Code != http.StatusOK {
		t.Fatalf("oauth callback cross-site with valid host = %d, want 200", r.Code)
	}
	if r := invokeRemoteHandler(h, http.MethodGet, "/api/auth/callback/github?code=abc&state=xyz", "198.51.100.9:9000", map[string]string{
		"X-Forwarded-Host": "desk.example.com",
		"Sec-Fetch-Site":   "cross-site",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("oauth callback with untrusted host = %d, want 403", r.Code)
	}
}

func TestSecurityMiddlewareRAGSyncDocsRBAC(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	resolve := func(r *http.Request, _ string) deskkit.Principal {
		switch r.Header.Get("Authorization") {
		case "Bearer admin-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:admin", ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}
		case "Bearer maint-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:maint", ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}
		case "Bearer member-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:member", ActorID: "usr:mem", ProjectRole: deskkit.ProjectRoleMember}
		case "Bearer viewer-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:viewer", ActorID: "usr:view", ProjectRole: deskkit.ProjectRoleViewer}
		case "Bearer ag-tok":
			return deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}
		case "Bearer cn-tok":
			return deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}
		default:
			return deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}
		}
	}
	mw := SecurityMiddleware(SecurityOptions{
		Host:             "desk.example.com",
		Mode:             "remote",
		PublicOrigin:     "https://desk.example.com",
		TrustedProxies:   trusted,
		ResolvePrincipal: resolve,
		CanAccess: func(p deskkit.Principal, method, path string) bool {
			return DefaultACLRegistry().CanAccessPrincipal(p, method, path, true)
		},
	})
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name  string
		token string
		want  int
	}{
		{name: "admin", token: "Bearer admin-tok", want: http.StatusOK},
		{name: "maintainer", token: "Bearer maint-tok", want: http.StatusForbidden},
		{name: "member", token: "Bearer member-tok", want: http.StatusForbidden},
		{name: "viewer", token: "Bearer viewer-tok", want: http.StatusForbidden},
		{name: "agent", token: "Bearer ag-tok", want: http.StatusForbidden},
		{name: "connector", token: "Bearer cn-tok", want: http.StatusForbidden},
	}

	for _, tc := range cases {
		rec := invokeRemoteHandler(h, http.MethodPost, "/api/rag/sync/docs", "10.0.0.2:9000", map[string]string{
			"X-Forwarded-Host":  "desk.example.com",
			"X-Forwarded-Proto": "https",
			"Origin":            "https://desk.example.com",
			"Authorization":     tc.token,
		})
		if rec.Code != tc.want {
			t.Errorf("POST /api/rag/sync/docs role=%s: got %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}
