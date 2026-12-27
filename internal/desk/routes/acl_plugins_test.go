package routes

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"vernier/internal/desk/deskkit"
)

type pluginACLEndpoint struct {
	method    string
	path      string
	adminOnly bool
}

var testPluginACLEndpoints = []pluginACLEndpoint{
	{method: http.MethodGet, path: "/api/plugins", adminOnly: false},
	{method: http.MethodGet, path: "/api/plugins/vernier.research", adminOnly: false},
	{method: http.MethodPost, path: "/api/plugins/vernier.research/enable", adminOnly: true},
	{method: http.MethodPost, path: "/api/plugins/vernier.research/disable", adminOnly: true},
	{method: http.MethodPost, path: "/api/plugins/repo-semgrep/trust", adminOnly: true},
	{method: http.MethodPost, path: "/api/plugins/vernier.research/test", adminOnly: true},
	{method: http.MethodPatch, path: "/api/plugins/vernier.research/config", adminOnly: true},
	{method: http.MethodPut, path: "/api/plugins/vernier.research/secrets/api_token", adminOnly: true},
	{method: http.MethodDelete, path: "/api/plugins/vernier.research/secrets/api_token", adminOnly: true},
}

func TestPluginsACLOperatorOnlyAndRemoteRBAC(t *testing.T) {
	reg := DefaultACLRegistry()

	// Local mode: only RoleOperator is allowed; agent, connector, unknown are denied.
	for _, ep := range testPluginACLEndpoints {
		for _, role := range []deskkit.PrincipalRole{
			deskkit.RoleOperator,
			deskkit.RoleAgent,
			deskkit.RoleConnector,
			deskkit.RoleUnknown,
		} {
			allowed, matched := reg.Authorize(role, ep.method, ep.path)
			want := role == deskkit.RoleOperator
			if !matched || allowed != want {
				t.Fatalf("local %s %s role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, role, matched, allowed, want)
			}
		}
	}

	// Remote mode: read-only GET allows any authenticated operator project role;
	// mutations and secret writes require ProjectRoleAdmin. Agents/connectors are always denied.
	remotePrincipals := []struct {
		name      string
		principal deskkit.Principal
		readOK    bool
		adminOK   bool
	}{
		{"admin", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true, true},
		{"maintainer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, true, false},
		{"member", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, true, false},
		{"viewer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, true, false},
		{"actor-without-role", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:norole"}, true, false},
		{"agent", deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}, false, false},
		{"connector", deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}, false, false},
		{"unknown", deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}, false, false},
	}
	for _, ep := range testPluginACLEndpoints {
		for _, tc := range remotePrincipals {
			want := tc.readOK
			if ep.adminOnly {
				want = tc.adminOK
			}
			allowed, matched := reg.AuthorizePrincipal(tc.principal, ep.method, ep.path, true)
			if !matched || allowed != want {
				t.Fatalf("remote %s %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, tc.name, matched, allowed, want)
			}
		}
	}
}

func TestPluginsACLDenyByDefaultUnregisteredAndUnsafePaths(t *testing.T) {
	reg := DefaultACLRegistry()
	admin := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}

	disallowed := []struct {
		method string
		path   string
	}{
		// Secrets are write-only (PUT/DELETE only).
		{http.MethodGet, "/api/plugins/vernier.research/secrets"},
		{http.MethodGet, "/api/plugins/vernier.research/secrets/api_token"},
		{http.MethodPost, "/api/plugins/vernier.research/secrets/api_token"},
		{http.MethodPatch, "/api/plugins/vernier.research/secrets/api_token"},
		// Unregistered methods on plugin endpoints.
		{http.MethodPost, "/api/plugins"},
		{http.MethodPut, "/api/plugins"},
		{http.MethodDelete, "/api/plugins"},
		{http.MethodPost, "/api/plugins/vernier.research"},
		{http.MethodPut, "/api/plugins/vernier.research"},
		{http.MethodDelete, "/api/plugins/vernier.research"},
		{http.MethodGet, "/api/plugins/vernier.research/enable"},
		{http.MethodGet, "/api/plugins/vernier.research/disable"},
		{http.MethodGet, "/api/plugins/vernier.research/trust"},
		{http.MethodGet, "/api/plugins/vernier.research/test"},
		{http.MethodGet, "/api/plugins/vernier.research/config"},
		{http.MethodPut, "/api/plugins/vernier.research/config"},
		{http.MethodPost, "/api/plugins/vernier.research/config"},
		// Unknown subpaths, trailing slashes, and traversal probes.
		{http.MethodGet, "/api/plugins/"},
		{http.MethodGet, "/api/plugins/vernier.research/"},
		{http.MethodPost, "/api/plugins/vernier.research/unknown"},
		{http.MethodGet, "/api/plugins/vernier.research/secrets/api_token/extra"},
		{http.MethodGet, "/api/plugins/../state"},
		{http.MethodGet, "/api/plugins//vernier.research"},
	}
	for _, ep := range disallowed {
		if reg.CanAccess(deskkit.RoleOperator, ep.method, ep.path) || reg.CanAccessPrincipal(admin, ep.method, ep.path, true) {
			t.Fatalf("unregistered or unsafe %s %s must be denied even for operator/admin", ep.method, ep.path)
		}
	}
}

func TestPluginsReservedBoundaryRejectsNonOperator(t *testing.T) {
	nonOperatorRoleSets := [][]deskkit.PrincipalRole{
		{deskkit.RoleAgent},
		{deskkit.RoleConnector},
		{deskkit.RoleOperator, deskkit.RoleAgent},
		{deskkit.RoleOperator, deskkit.RoleConnector},
		{deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector},
	}
	forbiddenTemplates := []RouteACLRule{
		{Method: http.MethodGet, Path: "/api/plugins"},
		{Method: http.MethodPost, Path: "/api/plugins"},
		{Method: http.MethodGet, Path: "/api/plugins/{id}"},
		{Method: http.MethodPost, Path: "/api/plugins/{id}/enable"},
		{Method: http.MethodPut, Path: "/api/plugins/{id}/secrets/{key}"},
		{Method: http.MethodPost, Path: "/api/plugins/demo/test"},
		{Method: http.MethodGet, Path: "/api/plugins/{id}", ExcludePaths: []string{"/api/plugins/other"}},
		{Method: http.MethodGet, PathPrefix: "/api/plugins/"},
		{Method: http.MethodPost, PathPrefix: "/api/plugins/sub/"},
	}

	for _, tmpl := range forbiddenTemplates {
		for _, roles := range nonOperatorRoleSets {
			reg := NewRouteRegistry[struct{}]()
			rule := tmpl
			rule.AllowedRoles = roles
			if err := reg.RegisterACL(rule); err == nil {
				t.Fatalf("RegisterACL(%s %s%s roles=%v) succeeded, want reserved boundary error",
					rule.Method, rule.Path, rule.PathPrefix, roles)
			}
		}
	}

	// MustRegisterACL panics at startup if a rule weakens /api/plugins or /api/plugins/*.
	for _, weakened := range []RouteACLRule{
		{Method: http.MethodGet, Path: "/api/plugins", AllowedRoles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent}},
		{Method: http.MethodPost, Path: "/api/plugins/{id}/trust", AllowedRoles: []deskkit.PrincipalRole{deskkit.RoleConnector}},
		{Method: http.MethodGet, PathPrefix: "/api/plugins/", AllowedRoles: []deskkit.PrincipalRole{deskkit.RoleAgent}},
	} {
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			NewRouteRegistry[struct{}]().MustRegisterACL(weakened)
		}()
		if !panicked {
			t.Fatalf("MustRegisterACL(%s %s%s) must panic on non-operator role", weakened.Method, weakened.Path, weakened.PathPrefix)
		}
	}

	// Operator-only rules remain valid, and sibling non-plugin paths are not falsely blocked.
	reg := NewRouteRegistry[struct{}]()
	if err := reg.RegisterACL(RouteACLRule{
		Method:       http.MethodGet,
		Path:         "/api/plugins",
		AllowedRoles: []deskkit.PrincipalRole{deskkit.RoleOperator},
	}); err != nil {
		t.Fatalf("operator-only /api/plugins failed: %v", err)
	}
	if err := reg.RegisterACL(RouteACLRule{
		Method:       http.MethodGet,
		Path:         "/api/plugins-meta",
		AllowedRoles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent},
	}); err != nil {
		t.Fatalf("sibling route /api/plugins-meta must not be blocked by /api/plugins boundary: %v", err)
	}
}

func newPluginsTestMiddlewareHandler(remote bool) http.Handler {
	resolve := func(r *http.Request, _ string) deskkit.Principal {
		switch r.Header.Get("Authorization") {
		case "Bearer op-local":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:local"}
		case "Bearer admin-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:admin", ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}
		case "Bearer maint-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:maint", ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}
		case "Bearer member-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:member", ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}
		case "Bearer viewer-tok":
			return deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:viewer", ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}
		case "Bearer agent-tok":
			return deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}
		case "Bearer conn-tok":
			return deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}
		default:
			return deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}
		}
	}
	opts := SecurityOptions{
		Host:             "127.0.0.1:8791",
		Mode:             "local",
		ResolvePrincipal: resolve,
		CanAccess: func(p deskkit.Principal, method, path string) bool {
			return DefaultACLRegistry().CanAccessPrincipal(p, method, path, remote)
		},
	}
	if remote {
		opts.Host = "desk.example.com"
		opts.Mode = "remote"
		opts.PublicOrigin = "https://desk.example.com"
		opts.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	}
	return SecurityMiddleware(opts)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
}

func TestSecurityMiddlewarePluginsHTTP403ForAgentsAndConnectors(t *testing.T) {
	localHandler := newPluginsTestMiddlewareHandler(false)
	for _, ep := range testPluginACLEndpoints {
		for _, tc := range []struct {
			name  string
			token string
			want  int
		}{
			{"operator", "Bearer op-local", http.StatusOK},
			{"agent", "Bearer agent-tok", http.StatusForbidden},
			{"connector", "Bearer conn-tok", http.StatusForbidden},
			{"unknown", "", http.StatusForbidden},
		} {
			req := httptest.NewRequest(ep.method, "http://127.0.0.1:8791"+ep.path, strings.NewReader(`{}`))
			req.Header.Set("Origin", "http://127.0.0.1:8791")
			if tc.token != "" {
				req.Header.Set("Authorization", tc.token)
			} else {
				req.Header.Set("X-VRN-Desk", "1")
			}
			rec := httptest.NewRecorder()
			localHandler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("local HTTP %s %s caller=%s: status=%d, want %d", ep.method, ep.path, tc.name, rec.Code, tc.want)
			}
		}
	}

	remoteHandler := newPluginsTestMiddlewareHandler(true)
	for _, ep := range testPluginACLEndpoints {
		for _, tc := range []struct {
			name    string
			token   string
			readSt  int
			adminSt int
		}{
			{"admin", "Bearer admin-tok", http.StatusOK, http.StatusOK},
			{"maintainer", "Bearer maint-tok", http.StatusOK, http.StatusForbidden},
			{"member", "Bearer member-tok", http.StatusOK, http.StatusForbidden},
			{"viewer", "Bearer viewer-tok", http.StatusOK, http.StatusForbidden},
			{"agent", "Bearer agent-tok", http.StatusForbidden, http.StatusForbidden},
			{"connector", "Bearer conn-tok", http.StatusForbidden, http.StatusForbidden},
			{"unauth", "", http.StatusUnauthorized, http.StatusUnauthorized},
		} {
			headers := map[string]string{
				"X-Forwarded-Host":  "desk.example.com",
				"X-Forwarded-Proto": "https",
				"Origin":            "https://desk.example.com",
			}
			if tc.token != "" {
				headers["Authorization"] = tc.token
			} else {
				headers["X-VRN-Desk"] = "1"
			}
			rec := invokeRemoteHandler(remoteHandler, ep.method, ep.path, "10.0.0.2:9000", headers)
			want := tc.readSt
			if ep.adminOnly {
				want = tc.adminSt
			}
			if rec.Code != want {
				t.Fatalf("remote HTTP %s %s caller=%s: status=%d, want %d", ep.method, ep.path, tc.name, rec.Code, want)
			}
			if want == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != bearerAuthChallenge {
				t.Fatalf("remote unauth %s %s missing WWW-Authenticate header, got %q", ep.method, ep.path, rec.Header().Get("WWW-Authenticate"))
			}
		}
	}
}

func TestPluginsToolsBridgeACLOperatorAndAgentRoutes(t *testing.T) {
	reg := DefaultACLRegistry()

	operatorToolsEndpoints := []struct {
		method         string
		path           string
		maintainerOnly bool
	}{
		{http.MethodGet, "/api/plugins/vrn-plugin-github/tools", false},
		{http.MethodPost, "/api/plugins/vrn-plugin-github/tools/call", true},
		{http.MethodGet, "/api/plugins/vrn-plugin-github/sources", false},
		{http.MethodPost, "/api/plugins/vrn-plugin-github/sources/fetch", false},
	}

	// Operator /api/plugins/{id}/tools|sources remain strictly operator-only.
	for _, ep := range operatorToolsEndpoints {
		for _, role := range []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector, deskkit.RoleUnknown} {
			allowed, matched := reg.Authorize(role, ep.method, ep.path)
			want := role == deskkit.RoleOperator
			if !matched || allowed != want {
				t.Fatalf("local operator %s %s role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, role, matched, allowed, want)
			}
		}
		for _, tc := range []struct {
			name    string
			p       deskkit.Principal
			readOK  bool
			maintOK bool
		}{
			{"admin", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true, true},
			{"maintainer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, true, true},
			{"member", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, true, false},
			{"viewer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, true, false},
			{"agent", deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}, false, false},
			{"connector", deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}, false, false},
		} {
			want := tc.readOK
			if ep.maintainerOnly {
				want = tc.maintOK
			}
			allowed, matched := reg.AuthorizePrincipal(tc.p, ep.method, ep.path, true)
			if !matched || allowed != want {
				t.Fatalf("remote operator %s %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, tc.name, matched, allowed, want)
			}
		}
	}

	agentToolsEndpoints := []struct {
		method      string
		path        string
		memberWrite bool
	}{
		{http.MethodGet, "/api/agent/plugins", false},
		{http.MethodGet, "/api/agent/plugins/vrn-plugin-github/tools", false},
		{http.MethodPost, "/api/agent/plugins/vrn-plugin-github/tools/call", true},
		{http.MethodGet, "/api/agent/plugins/vrn-plugin-github/sources", false},
		{http.MethodPost, "/api/agent/plugins/vrn-plugin-github/sources/fetch", false},
	}

	// Agent /api/agent/plugins and /api/agent/plugins/{id}/tools|sources allow operator and agent, deny connector/unknown.
	for _, ep := range agentToolsEndpoints {
		for _, role := range []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector, deskkit.RoleUnknown} {
			allowed, matched := reg.Authorize(role, ep.method, ep.path)
			want := role == deskkit.RoleOperator || role == deskkit.RoleAgent
			if !matched || allowed != want {
				t.Fatalf("local agent %s %s role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, role, matched, allowed, want)
			}
		}
		for _, tc := range []struct {
			name    string
			p       deskkit.Principal
			readOK  bool
			writeOK bool
		}{
			{"admin", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true, true},
			{"maintainer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, true, true},
			{"member", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, true, true},
			{"viewer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, true, false},
			{"agent", deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}, true, true},
			{"connector", deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}, false, false},
		} {
			want := tc.readOK
			if ep.memberWrite {
				want = tc.writeOK
			}
			allowed, matched := reg.AuthorizePrincipal(tc.p, ep.method, ep.path, true)
			if !matched || allowed != want {
				t.Fatalf("remote agent %s %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, tc.name, matched, allowed, want)
			}
		}
	}

	// Unregistered methods on agent/operator tools & sources endpoints remain denied.
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/api/plugins/vrn-plugin-github/tools"},
		{http.MethodGet, "/api/plugins/vrn-plugin-github/tools/call"},
		{http.MethodPost, "/api/plugins/vrn-plugin-github/sources"},
		{http.MethodGet, "/api/plugins/vrn-plugin-github/sources/fetch"},
		{http.MethodPost, "/api/agent/plugins/vrn-plugin-github/tools"},
		{http.MethodGet, "/api/agent/plugins/vrn-plugin-github/tools/call"},
		{http.MethodPost, "/api/agent/plugins/vrn-plugin-github/sources"},
		{http.MethodGet, "/api/agent/plugins/vrn-plugin-github/sources/fetch"},
		{http.MethodPost, "/api/agent/plugins/vrn-plugin-github/enable"},
		{http.MethodPut, "/api/agent/plugins/vrn-plugin-github/secrets/github_token"},
	} {
		if reg.CanAccess(deskkit.RoleOperator, ep.method, ep.path) || reg.CanAccess(deskkit.RoleAgent, ep.method, ep.path) {
			t.Fatalf("unregistered %s %s must remain denied", ep.method, ep.path)
		}
	}
}

func TestAgentPluginsListACLAndSecurityMiddlewareHTTP(t *testing.T) {
	reg := DefaultACLRegistry()
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/api/agent/plugins"},
		{http.MethodPut, "/api/agent/plugins"},
		{http.MethodPatch, "/api/agent/plugins"},
		{http.MethodDelete, "/api/agent/plugins"},
		{http.MethodGet, "/api/agent/plugins/"},
		{http.MethodGet, "/api/agent/plugins/vrn-plugin-github"},
	} {
		if reg.CanAccess(deskkit.RoleOperator, ep.method, ep.path) || reg.CanAccess(deskkit.RoleAgent, ep.method, ep.path) {
			t.Fatalf("unregistered %s %s must remain denied", ep.method, ep.path)
		}
	}

	localHandler := newPluginsTestMiddlewareHandler(false)
	for _, tc := range []struct {
		name  string
		token string
		want  int
	}{
		{"operator", "Bearer op-local", http.StatusOK},
		{"agent", "Bearer agent-tok", http.StatusOK},
		{"connector", "Bearer conn-tok", http.StatusForbidden},
		{"unknown", "", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/api/agent/plugins", nil)
		if tc.token != "" {
			req.Header.Set("Authorization", tc.token)
		} else {
			req.Header.Set("X-VRN-Desk", "1")
		}
		rec := httptest.NewRecorder()
		localHandler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("local HTTP GET /api/agent/plugins caller=%s: status=%d, want %d", tc.name, rec.Code, tc.want)
		}
	}

	remoteHandler := newPluginsTestMiddlewareHandler(true)
	for _, tc := range []struct {
		name  string
		token string
		want  int
	}{
		{"admin", "Bearer admin-tok", http.StatusOK},
		{"viewer", "Bearer viewer-tok", http.StatusOK},
		{"agent", "Bearer agent-tok", http.StatusOK},
		{"connector", "Bearer conn-tok", http.StatusForbidden},
		{"unauth", "", http.StatusUnauthorized},
	} {
		headers := map[string]string{
			"X-Forwarded-Host":  "desk.example.com",
			"X-Forwarded-Proto": "https",
		}
		if tc.token != "" {
			headers["Authorization"] = tc.token
		} else {
			headers["X-VRN-Desk"] = "1"
		}
		rec := invokeRemoteHandler(remoteHandler, http.MethodGet, "/api/agent/plugins", "10.0.0.2:9000", headers)
		if rec.Code != tc.want {
			t.Fatalf("remote HTTP GET /api/agent/plugins caller=%s: status=%d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}
