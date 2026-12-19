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
