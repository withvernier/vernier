package desk

import (
	"encoding/json"
	"net/http"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/routes"
)

func TestProvenanceRoutesACLAllowlistAndRemoteRBAC(t *testing.T) {
	defaultReg := routes.DefaultACLRegistry()
	deskReg := newDeskRouteRegistry()

	endpoints := []string{
		"/api/reviews/42/provenance",
		"/api/tasks/VRN-1221/provenance",
		"/api/tasks/002ccf47-42df-4c72-b41b-c5395ffe28ac/provenance",
	}

	// Local mode: operator and agent allowed; connector and unknown denied.
	for _, ep := range endpoints {
		for _, role := range []deskkit.PrincipalRole{
			deskkit.RoleOperator,
			deskkit.RoleAgent,
			deskkit.RoleConnector,
			deskkit.RoleUnknown,
		} {
			want := role == deskkit.RoleOperator || role == deskkit.RoleAgent
			for name, check := range map[string]func(deskkit.PrincipalRole, string, string) (bool, bool){
				"defaultACL": defaultReg.Authorize,
				"deskReg":    deskReg.Authorize,
			} {
				allowed, matched := check(role, http.MethodGet, ep)
				if !matched || allowed != want {
					t.Fatalf("%s local GET %s role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
						name, ep, role, matched, allowed, want)
				}
			}
		}
	}

	// Remote mode: authenticated operators (all project roles) and agents allowed; connector and unknown denied.
	remotePrincipals := []struct {
		name      string
		principal deskkit.Principal
		want      bool
	}{
		{"admin", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true},
		{"maintainer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, true},
		{"member", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, true},
		{"viewer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, true},
		{"agent", deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}, true},
		{"connector", deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}, false},
		{"unknown", deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}, false},
	}
	for _, ep := range endpoints {
		for _, tc := range remotePrincipals {
			allowed, matched := deskReg.AuthorizePrincipal(tc.principal, http.MethodGet, ep, true)
			if !matched || allowed != tc.want {
				t.Fatalf("remote GET %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep, tc.name, matched, allowed, tc.want)
			}
		}
	}

	// Deny-by-default for non-GET methods even for remote admin and local operator.
	admin := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}
	for _, ep := range endpoints {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			if deskReg.CanAccessPrincipal(admin, method, ep, true) || deskReg.CanAccess(RoleOperator, method, ep) {
				t.Fatalf("unregistered %s %s must be denied", method, ep)
			}
		}
	}

	// Path traversal, trailing slash, and extra segment probes must be denied.
	unsafePaths := []string{
		"/api/reviews/42/provenance/",
		"/api/reviews/42/provenance/extra",
		"/api/tasks/VRN-1221/provenance/",
		"/api/tasks/VRN-1221/provenance/extra",
		"/api/reviews/../tasks/1/provenance",
		"/api/tasks//1/provenance",
	}
	for _, p := range unsafePaths {
		if deskReg.CanAccessPrincipal(admin, http.MethodGet, p, true) || deskReg.CanAccess(RoleOperator, http.MethodGet, p) {
			t.Fatalf("unsafe path GET %s must be denied", p)
		}
	}
}

func TestProvenanceRoutesExposedInOpenAPISpec(t *testing.T) {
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

	for _, p := range []string{"/api/reviews/{id}/provenance", "/api/tasks/{id}/provenance"} {
		methods, ok := spec.Paths[p]
		if !ok {
			t.Fatalf("OpenAPI spec missing %s", p)
		}
		if _, hasGet := methods["get"]; !hasGet {
			t.Fatalf("OpenAPI spec %s missing GET operation", p)
		}
		if len(methods) != 1 {
			t.Fatalf("OpenAPI spec %s must expose read-only GET only, got %v", p, methods)
		}
	}
}

func TestProvenanceHandlerDefensivePrincipalGuard(t *testing.T) {
	allowedRoles := []deskkit.PrincipalRole{deskkit.RoleOperator, deskkit.RoleAgent}
	for _, role := range allowedRoles {
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: role})
		if err := requireProvenancePrincipal(ctx); err != nil {
			t.Fatalf("requireProvenancePrincipal(%s) = %v, want nil", role, err)
		}
	}
	deniedRoles := []deskkit.PrincipalRole{deskkit.RoleConnector, deskkit.RoleUnknown}
	for _, role := range deniedRoles {
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: role})
		if err := requireProvenancePrincipal(ctx); err == nil {
			t.Fatalf("requireProvenancePrincipal(%s) = nil, want 403 error", role)
		}
	}
}
