package desk

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/routes"
)

func TestPlugindeskMountedRoutesHaveExplicitACLAndEnforceOperatorBoundary(t *testing.T) {
	t.Parallel()
	reg := newDeskRouteRegistry()
	mux := http.NewServeMux()
	plugindesk.MountMux(mux, func() (*plugindesk.Runtime, error) {
		return nil, http.ErrAbortHandler
	})

	operatorOnlyPluginRoutes := []struct {
		method    string
		path      string
		adminOnly bool
	}{
		{http.MethodGet, "/api/plugins", false},
		{http.MethodGet, "/api/plugins/sample-id", false},
		{http.MethodPost, "/api/plugins/sample-id/enable", true},
		{http.MethodPost, "/api/plugins/sample-id/disable", true},
		{http.MethodPost, "/api/plugins/sample-id/trust", true},
		{http.MethodPost, "/api/plugins/sample-id/test", true},
		{http.MethodPatch, "/api/plugins/sample-id/config", true},
		{http.MethodPut, "/api/plugins/sample-id/secrets/api_key", true},
		{http.MethodDelete, "/api/plugins/sample-id/secrets/api_key", true},
		{http.MethodGet, "/api/plugins/sample-id/tools", false},
		{http.MethodPost, "/api/plugins/sample-id/tools/call", true},
		{http.MethodGet, "/api/plugins/sample-id/sources", false},
		{http.MethodPost, "/api/plugins/sample-id/sources/fetch", false},
	}
	for _, rt := range operatorOnlyPluginRoutes {
		req := httptest.NewRequest(rt.method, rt.path, nil)
		_, pat := mux.Handler(req)
		if pat == "" {
			t.Errorf("plugindesk route %s %s not mounted on ServeMux", rt.method, rt.path)
		}
		if allowed, matched := reg.Authorize(RoleOperator, rt.method, rt.path); !matched || !allowed {
			t.Errorf("operator missing explicit ACL for %s %s (matched=%v allowed=%v)", rt.method, rt.path, matched, allowed)
		}
		for _, deniedRole := range []deskkit.PrincipalRole{RoleAgent, RoleConnector} {
			if allowed, _ := reg.Authorize(deniedRole, rt.method, rt.path); allowed {
				t.Errorf("role %s must be denied on operator-only plugin route %s %s", deniedRole, rt.method, rt.path)
			}
		}
		if rt.adminOnly {
			viewer := deskkit.Principal{Role: RoleOperator, ActorID: "viewer-1", ProjectRole: "viewer"}
			if reg.CanAccessPrincipal(viewer, rt.method, rt.path, true) {
				t.Errorf("remote viewer must be denied privileged plugin route %s %s", rt.method, rt.path)
			}
		}
	}

	agentPluginRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/agent/plugins/sample-id/tools"},
		{http.MethodPost, "/api/agent/plugins/sample-id/tools/call"},
		{http.MethodGet, "/api/agent/plugins/sample-id/sources"},
		{http.MethodPost, "/api/agent/plugins/sample-id/sources/fetch"},
	}
	for _, rt := range agentPluginRoutes {
		req := httptest.NewRequest(rt.method, rt.path, nil)
		_, pat := mux.Handler(req)
		if pat == "" {
			t.Errorf("agent plugindesk route %s %s not mounted on ServeMux", rt.method, rt.path)
		}
		for _, role := range []deskkit.PrincipalRole{RoleOperator, RoleAgent} {
			if allowed, matched := reg.Authorize(role, rt.method, rt.path); !matched || !allowed {
				t.Errorf("role %s missing explicit ACL for %s %s (matched=%v allowed=%v)", role, rt.method, rt.path, matched, allowed)
			}
		}
		if allowed, _ := reg.Authorize(RoleConnector, rt.method, rt.path); allowed {
			t.Errorf("connector must be denied on agent plugin route %s %s", rt.method, rt.path)
		}
	}
}

func TestCheckReservedBoundaryRejectsNonOperatorOnSensitiveRoutes(t *testing.T) {
	t.Parallel()
	reservedCases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/config/effective"},
		{http.MethodPost, "/api/backup/export"},
		{http.MethodGet, "/api/auth/tokens"},
		{http.MethodDelete, "/api/auth/tokens/tok-1"},
		{http.MethodGet, "/api/auth/members"},
		{http.MethodDelete, "/api/auth/members/user-1"},
		{http.MethodGet, "/api/auth/git-secrets"},
		{http.MethodPut, "/api/auth/git-secrets"},
	}
	for _, tc := range reservedCases {
		for _, role := range []deskkit.PrincipalRole{RoleAgent, RoleConnector} {
			reg := routes.NewRouteRegistry[struct{}]()
			err := reg.RegisterACL(routes.RouteACLRule{
				Method:       tc.method,
				Path:         tc.path,
				AllowedRoles: []deskkit.PrincipalRole{role},
			})
			if err == nil {
				t.Errorf("RegisterACL unexpectedly allowed role %s on reserved route %s %s", role, tc.method, tc.path)
			}
		}
	}
}
