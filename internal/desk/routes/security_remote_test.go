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
		{http.MethodPost, "/api/coordinator/runners/codex/dry-run", true},
		{http.MethodPost, "/p/demo/api/coordinator/runners/codex/dry-run", true},
		{http.MethodGet, "/api/rag/reindex", false},
		{http.MethodPost, "/api/coordinator/runners//dry-run", false},
	} {
		if got := IsLongRunningWriteRoute(tc.method, tc.path); got != tc.want {
			t.Errorf("IsLongRunningWriteRoute(%q, %q) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
