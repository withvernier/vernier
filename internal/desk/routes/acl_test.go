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

func TestOperatorHunkNotesACLPrivateProjectHumanOnly(t *testing.T) {
	reg := DefaultACLRegistry()
	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/tasks/VRN-1214/hunk-notes"},
		{http.MethodPost, "/api/tasks/VRN-1214/hunk-notes"},
		{http.MethodPatch, "/api/tasks/VRN-1214/hunk-notes/42"},
		{http.MethodDelete, "/api/tasks/VRN-1214/hunk-notes/42"},
		{http.MethodPost, "/api/tasks/VRN-1214/hunk-notes/42/promote"},
	}

	// Local mode: local operator allowed; agent, connector, unknown denied.
	for _, ep := range endpoints {
		for _, role := range []deskkit.PrincipalRole{
			deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector, deskkit.RoleUnknown,
		} {
			allowed, matched := reg.Authorize(role, ep.method, ep.path)
			want := role == deskkit.RoleOperator
			if !matched || allowed != want {
				t.Fatalf("local %s %s role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, role, matched, allowed, want)
			}
		}
	}

	// Remote mode: 2D IFC private = project-human-only (admin/maintainer only; member/viewer/agent/connector/unknown denied).
	remotePrincipals := []struct {
		name      string
		principal deskkit.Principal
		want      bool
	}{
		{"admin", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true},
		{"maintainer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, true},
		{"member", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, false},
		{"viewer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, false},
		{"actor-without-role", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:norole"}, false},
		{"agent", deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}, false},
		{"connector", deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}, false},
		{"unknown", deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}, false},
	}
	for _, ep := range endpoints {
		for _, tc := range remotePrincipals {
			allowed, matched := reg.AuthorizePrincipal(tc.principal, ep.method, ep.path, true)
			if !matched || allowed != tc.want {
				t.Fatalf("remote %s %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, tc.name, matched, allowed, tc.want)
			}
		}
	}

	// Unregistered methods must stay deny-by-default even for remote admin and local operator.
	disallowed := []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/tasks/VRN-1214/hunk-notes"},
		{http.MethodDelete, "/api/tasks/VRN-1214/hunk-notes"},
		{http.MethodGet, "/api/tasks/VRN-1214/hunk-notes/42"},
		{http.MethodPut, "/api/tasks/VRN-1214/hunk-notes/42"},
		{http.MethodGet, "/api/tasks/VRN-1214/hunk-notes/42/promote"},
	}
	admin := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}
	for _, ep := range disallowed {
		if reg.CanAccessPrincipal(admin, ep.method, ep.path, true) || reg.CanAccess(deskkit.RoleOperator, ep.method, ep.path) {
			t.Fatalf("unregistered %s %s must be denied", ep.method, ep.path)
		}
	}

	// Agents cannot invoke return/return_merge/decide via /api/action to trigger promote.
	for _, forbiddenAction := range []string{"return", "return_merge", "decide", "decide_batch"} {
		if AgentAllowedActions[forbiddenAction] {
			t.Fatalf("AgentAllowedActions must not allow %q", forbiddenAction)
		}
	}
}

func TestReviewSubthreadACLOperatorMaintainerOnly(t *testing.T) {
	reg := DefaultACLRegistry()
	const path = "/api/tasks/VRN-1224/review-subthread"

	// Local mode: local operator allowed; agent, connector, unknown denied.
	for _, role := range []deskkit.PrincipalRole{
		deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector, deskkit.RoleUnknown,
	} {
		allowed, matched := reg.Authorize(role, http.MethodPost, path)
		want := role == deskkit.RoleOperator
		if !matched || allowed != want {
			t.Fatalf("local POST %s role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				path, role, matched, allowed, want)
		}
	}

	// Remote mode: admin/maintainer allowed; member/viewer/agent/connector/unknown denied.
	remotePrincipals := []struct {
		name      string
		principal deskkit.Principal
		want      bool
	}{
		{"admin", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true},
		{"maintainer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, true},
		{"member", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, false},
		{"viewer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, false},
		{"actor-without-role", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:norole"}, false},
		{"agent", deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}, false},
		{"connector", deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}, false},
		{"unknown", deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}, false},
	}
	for _, tc := range remotePrincipals {
		allowed, matched := reg.AuthorizePrincipal(tc.principal, http.MethodPost, path, true)
		if !matched || allowed != tc.want {
			t.Fatalf("remote POST %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
				path, tc.name, matched, allowed, tc.want)
		}
	}

	// Unregistered HTTP methods must stay deny-by-default even for remote admin and local operator.
	admin := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if reg.CanAccessPrincipal(admin, method, path, true) || reg.CanAccess(deskkit.RoleOperator, method, path) {
			t.Fatalf("unregistered %s %s must be denied", method, path)
		}
	}
}

func TestRunSnapshotsACLMatrix(t *testing.T) {
	reg := DefaultACLRegistry()
	readEndpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/runs/42/snapshots"},
		{http.MethodGet, "/api/runs/42/snapshots/diff"},
	}
	writeEndpoints := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/runs/42/snapshots"},
		{http.MethodPost, "/api/runs/42/snapshots/blobs"},
	}

	// Local mode: operator and agent allowed; connector and unknown denied.
	for _, ep := range append(readEndpoints, writeEndpoints...) {
		for _, role := range []deskkit.PrincipalRole{
			deskkit.RoleOperator, deskkit.RoleAgent, deskkit.RoleConnector, deskkit.RoleUnknown,
		} {
			allowed, matched := reg.Authorize(role, ep.method, ep.path)
			want := role == deskkit.RoleOperator || role == deskkit.RoleAgent
			if !matched || allowed != want {
				t.Fatalf("local %s %s role=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, role, matched, allowed, want)
			}
		}
	}

	// Remote mode: read allows admin/maintainer/member/viewer/agent; write denies viewer and actor-without-role.
	remoteCases := []struct {
		name      string
		principal deskkit.Principal
		wantRead  bool
		wantWrite bool
	}{
		{"admin", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}, true, true},
		{"maintainer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:maint", ProjectRole: deskkit.ProjectRoleMaintainer}, true, true},
		{"member", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:member", ProjectRole: deskkit.ProjectRoleMember}, true, true},
		{"viewer", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:viewer", ProjectRole: deskkit.ProjectRoleViewer}, true, false},
		{"actor-without-role", deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:norole"}, true, false},
		{"agent", deskkit.Principal{Role: deskkit.RoleAgent, ID: "agent:token"}, true, true},
		{"connector", deskkit.Principal{Role: deskkit.RoleConnector, ID: "connector:token"}, false, false},
		{"unknown", deskkit.Principal{Role: deskkit.RoleUnknown, ID: "unknown"}, false, false},
	}
	for _, tc := range remoteCases {
		for _, ep := range readEndpoints {
			allowed, matched := reg.AuthorizePrincipal(tc.principal, ep.method, ep.path, true)
			if !matched || allowed != tc.wantRead {
				t.Fatalf("remote read %s %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, tc.name, matched, allowed, tc.wantRead)
			}
		}
		for _, ep := range writeEndpoints {
			allowed, matched := reg.AuthorizePrincipal(tc.principal, ep.method, ep.path, true)
			if !matched || allowed != tc.wantWrite {
				t.Fatalf("remote write %s %s principal=%s: matched=%v allowed=%v, want matched=true allowed=%v",
					ep.method, ep.path, tc.name, matched, allowed, tc.wantWrite)
			}
		}
	}

	// Unregistered HTTP methods and sibling routes remain strictly deny-by-default.
	disallowed := []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/runs/42/snapshots"},
		{http.MethodPatch, "/api/runs/42/snapshots"},
		{http.MethodDelete, "/api/runs/42/snapshots"},
		{http.MethodGet, "/api/runs/42/snapshots/blobs"},
		{http.MethodDelete, "/api/runs/42/snapshots/blobs"},
		{http.MethodPost, "/api/runs/42/snapshots/diff"},
		{http.MethodDelete, "/api/runs/42/snapshots/diff"},
		{http.MethodGet, "/api/runs/42/other"},
	}
	admin := deskkit.Principal{Role: deskkit.RoleOperator, ActorID: "usr:admin", ProjectRole: deskkit.ProjectRoleAdmin}
	for _, ep := range disallowed {
		if reg.CanAccessPrincipal(admin, ep.method, ep.path, true) || reg.CanAccess(deskkit.RoleOperator, ep.method, ep.path) {
			t.Fatalf("unregistered %s %s must be denied", ep.method, ep.path)
		}
	}
}
