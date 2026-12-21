package routes

import (
	"net/http"
	"testing"

	"vernier/internal/desk/deskkit"
)

func TestRegistryRoleIsolation(t *testing.T) {
	registry := NewRouteRegistry[struct{}]()
	rule := RouteACLRule{Method: http.MethodGet, Path: "/api/sample/{key}", AllowedRoles: []deskkit.PrincipalRole{deskkit.RoleOperator}}
	if err := registry.RegisterACL(rule); err != nil {
		t.Fatal(err)
	}
	rule.AllowedRoles[0] = deskkit.RoleAgent
	for _, role := range []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleUnknown} {
		allowed, matched := registry.Authorize(role, http.MethodGet, "/api/sample/123")
		if !matched || allowed != (role == deskkit.RoleOperator) {
			t.Fatalf("role %s matched=%v allowed=%v", role, matched, allowed)
		}
	}
}

func TestMergeBatchPlanACLOperatorOnly(t *testing.T) {
	reg := DefaultACLRegistry()
	for _, role := range []deskkit.PrincipalRole{
		deskkit.RoleOperator,
		deskkit.RoleAgent,
		deskkit.RoleConnector,
		deskkit.RoleUnknown,
	} {
		allowed, matched := reg.Authorize(role, http.MethodPost, "/api/git/merge-batch/plan")
		wantAllowed := role == deskkit.RoleOperator
		if !matched || allowed != wantAllowed {
			t.Fatalf("POST /api/git/merge-batch/plan role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				role, matched, allowed, wantAllowed)
		}
		if reg.CanAccess(role, http.MethodGet, "/api/git/merge-batch/plan") {
			t.Fatalf("GET /api/git/merge-batch/plan must be denied for role=%s", role)
		}
	}

	custom := NewRouteRegistry[struct{}]()
	if err := custom.RegisterACL(RouteACLRule{
		Method:       http.MethodPost,
		Path:         "/api/git/merge-batch/plan",
		AllowedRoles: []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent},
	}); err == nil {
		t.Fatal("expected reserved boundary error when granting agent access to /api/git/merge-batch/plan")
	}
}

func TestWavePlanACLOperatorAndAgent(t *testing.T) {
	reg := DefaultACLRegistry()
	for _, role := range []deskkit.PrincipalRole{
		deskkit.RoleOperator,
		deskkit.RoleAgent,
		deskkit.RoleConnector,
		deskkit.RoleUnknown,
	} {
		allowed, matched := reg.Authorize(role, http.MethodPost, "/api/waves/plan")
		wantAllowed := role == deskkit.RoleOperator || role == deskkit.RoleAgent
		if !matched || allowed != wantAllowed {
			t.Fatalf("POST /api/waves/plan role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				role, matched, allowed, wantAllowed)
		}
		if reg.CanAccess(role, http.MethodPut, "/api/waves/plan") || reg.CanAccess(role, http.MethodDelete, "/api/waves/plan") {
			t.Fatalf("PUT/DELETE /api/waves/plan must be denied for role=%s", role)
		}
	}
}
