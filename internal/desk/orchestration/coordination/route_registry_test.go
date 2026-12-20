package coordination_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"vernier/internal/desk/routes"
)

type demoFeatureResp struct {
	Body struct {
		Feature string `json:"feature"`
		ID      string `json:"id,omitempty"`
		Role    string `json:"role"`
	}
}

type demoFeatureIDInput struct {
	ID string `path:"id"`
}

func registerDemoFeatureForTest(t *testing.T) {
	t.Helper()
	saved := defaultRouteRegistry
	reg := NewRouteRegistry()
	reg.MustRegisterACL(RouteACLRule{
		Method:       http.MethodGet,
		Path:         "/api/openapi.json",
		AllowedRoles: []PrincipalRole{RoleOperator, RoleAgent},
	})
	defaultRouteRegistry = reg
	t.Cleanup(func() { defaultRouteRegistry = saved })

	RegisterFeatureAPI("demo-feature", func(api huma.API, _ *App) {
		huma.Register(api, huma.Operation{
			OperationID: "demo-feature-list",
			Method:      http.MethodGet,
			Path:        "/api/demo-feature/items",
		}, func(ctx context.Context, _ *struct{}) (*demoFeatureResp, error) {
			out := &demoFeatureResp{}
			out.Body.Feature = "items"
			out.Body.Role = string(principalFromContext(ctx).Role)
			return out, nil
		})
		huma.Register(api, huma.Operation{
			OperationID: "demo-feature-get",
			Method:      http.MethodGet,
			Path:        "/api/demo-feature/items/{id}",
		}, func(ctx context.Context, in *demoFeatureIDInput) (*demoFeatureResp, error) {
			out := &demoFeatureResp{}
			out.Body.Feature = "item"
			out.Body.ID = in.ID
			out.Body.Role = string(principalFromContext(ctx).Role)
			return out, nil
		})
		huma.Register(api, huma.Operation{
			OperationID: "demo-feature-admin",
			Method:      http.MethodPost,
			Path:        "/api/demo-feature/admin",
		}, func(ctx context.Context, _ *struct{}) (*demoFeatureResp, error) {
			out := &demoFeatureResp{}
			out.Body.Feature = "admin"
			out.Body.Role = string(principalFromContext(ctx).Role)
			return out, nil
		})
		huma.Register(api, huma.Operation{
			OperationID: "demo-feature-hook",
			Method:      http.MethodPost,
			Path:        "/api/demo-feature/hook",
		}, func(ctx context.Context, _ *struct{}) (*demoFeatureResp, error) {
			out := &demoFeatureResp{}
			out.Body.Feature = "hook"
			out.Body.Role = string(principalFromContext(ctx).Role)
			return out, nil
		})
	})

	RegisterFeatureMux("demo-mux", func(mux *http.ServeMux, _ *App) {
		mux.HandleFunc("GET /api/demo-mux/ping", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("pong:" + string(principalFromContext(r.Context()).Role)))
		})
	})

	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodGet,
		Path:         "/api/demo-feature/items",
		AllowedRoles: []PrincipalRole{RoleOperator, RoleAgent},
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodGet,
		Path:         "/api/demo-feature/items/{id}",
		AllowedRoles: []PrincipalRole{RoleAgent},
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodPost,
		Path:         "/api/demo-feature/admin",
		AllowedRoles: []PrincipalRole{RoleOperator},
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodPost,
		Path:         "/api/demo-feature/hook",
		AllowedRoles: []PrincipalRole{RoleConnector},
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodGet,
		PathPrefix:   "/api/demo-mux/",
		AllowedRoles: []PrincipalRole{RoleOperator, RoleAgent},
	})
}

func TestRouteRegistryFeatureHumaAndMuxEndToEnd(t *testing.T) {
	registerDemoFeatureForTest(t)

	app := &App{authRoot: t.TempDir()}
	const host = "127.0.0.1:8791"
	handler := app.Handler(host)

	call := func(method, path, caller string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://"+host+path, nil)
		req.Host = host
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		switch caller {
		case "operator":
			req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		case "connector":
			req.Header.Set("Authorization", "Bearer "+app.ConnectorToken())
		case "agent":
			req.Header.Set("X-VRN-Actor", "agent")
		case "spoofed-operator":
			req.Header.Set("X-VRN-Actor", "operator")
		case "unknown":
			// No credentials or actor header.
		default:
			t.Fatalf("unknown caller %q", caller)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	cases := []struct {
		method     string
		path       string
		caller     string
		wantStatus int
		wantSubstr string
	}{
		// Huma route allowed for operator + agent.
		{http.MethodGet, "/api/demo-feature/items", "operator", http.StatusOK, `"role":"operator"`},
		{http.MethodGet, "/api/demo-feature/items", "agent", http.StatusOK, `"role":"agent"`},
		{http.MethodGet, "/api/demo-feature/items", "connector", http.StatusForbidden, ""},
		{http.MethodGet, "/api/demo-feature/items", "spoofed-operator", http.StatusForbidden, ""},
		{http.MethodGet, "/api/demo-feature/items", "unknown", http.StatusForbidden, ""},

		// Huma templated route strictly agent-only.
		{http.MethodGet, "/api/demo-feature/items/42", "agent", http.StatusOK, `"id":"42"`},
		{http.MethodGet, "/api/demo-feature/items/42", "operator", http.StatusForbidden, ""},
		{http.MethodGet, "/api/demo-feature/items/42", "connector", http.StatusForbidden, ""},
		{http.MethodGet, "/api/demo-feature/items/42", "unknown", http.StatusForbidden, ""},

		// Huma POST route strictly operator-only.
		{http.MethodPost, "/api/demo-feature/admin", "operator", http.StatusOK, `"feature":"admin"`},
		{http.MethodPost, "/api/demo-feature/admin", "agent", http.StatusForbidden, ""},
		{http.MethodPost, "/api/demo-feature/admin", "connector", http.StatusForbidden, ""},
		{http.MethodPost, "/api/demo-feature/admin", "unknown", http.StatusForbidden, ""},

		// Huma POST route strictly connector-only.
		{http.MethodPost, "/api/demo-feature/hook", "connector", http.StatusOK, `"feature":"hook"`},
		{http.MethodPost, "/api/demo-feature/hook", "operator", http.StatusForbidden, ""},
		{http.MethodPost, "/api/demo-feature/hook", "agent", http.StatusForbidden, ""},
		{http.MethodPost, "/api/demo-feature/hook", "unknown", http.StatusForbidden, ""},

		// Raw ServeMux route under PathPrefix.
		{http.MethodGet, "/api/demo-mux/ping", "operator", http.StatusOK, "pong:operator"},
		{http.MethodGet, "/api/demo-mux/ping", "agent", http.StatusOK, "pong:agent"},
		{http.MethodGet, "/api/demo-mux/ping", "connector", http.StatusForbidden, ""},
		{http.MethodGet, "/api/demo-mux/ping", "unknown", http.StatusForbidden, ""},

		// Wrong HTTP method on registered path stays deny-by-default.
		{http.MethodPost, "/api/demo-feature/items", "agent", http.StatusForbidden, ""},
		{http.MethodPost, "/api/demo-mux/ping", "agent", http.StatusForbidden, ""},

		// Unregistered paths remain strictly 403 deny-by-default.
		{http.MethodGet, "/api/demo-feature/unregistered", "agent", http.StatusForbidden, ""},
		{http.MethodGet, "/api/demo-feature/unregistered", "connector", http.StatusForbidden, ""},
		{http.MethodGet, "/api/demo-feature/unregistered", "unknown", http.StatusForbidden, ""},
		{http.MethodGet, "/api/completely-unknown/route", "agent", http.StatusForbidden, ""},
		{http.MethodGet, "/api/demo-mux/../coordinator/status", "agent", http.StatusForbidden, ""},
	}

	for _, tc := range cases {
		rec := call(tc.method, tc.path, tc.caller)
		if rec.Code != tc.wantStatus {
			t.Fatalf("%s %s (%s): got %d, want %d (body=%s)",
				tc.method, tc.path, tc.caller, rec.Code, tc.wantStatus, rec.Body.String())
		}
		if tc.wantStatus == http.StatusForbidden {
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
				t.Fatalf("%s %s (%s): 403 Content-Type = %q, want application/problem+json",
					tc.method, tc.path, tc.caller, ct)
			}
		}
		if tc.wantSubstr != "" && !strings.Contains(rec.Body.String(), tc.wantSubstr) {
			t.Fatalf("%s %s (%s): body %q missing %q",
				tc.method, tc.path, tc.caller, rec.Body.String(), tc.wantSubstr)
		}
	}

	// Verify Huma feature routes are exposed in /api/openapi.json without editing http.go.
	oaRec := call(http.MethodGet, "/api/openapi.json", "operator")
	if oaRec.Code != http.StatusOK {
		t.Fatalf("GET /api/openapi.json = %d: %s", oaRec.Code, oaRec.Body.String())
	}
	var spec struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(oaRec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode openapi.json: %v", err)
	}
	for _, want := range []string{"/api/demo-feature/items", "/api/demo-feature/items/{id}", "/api/demo-feature/admin", "/api/demo-feature/hook"} {
		if _, ok := spec.Paths[want]; !ok {
			t.Errorf("openapi.json missing registered feature route %q", want)
		}
	}
}

func TestRouteRegistryACLValidationFailClosed(t *testing.T) {
	t.Parallel()
	invalidRules := []struct {
		name string
		rule RouteACLRule
	}{
		{"nil_roles", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/a", AllowedRoles: nil}},
		{"empty_roles", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/a", AllowedRoles: []PrincipalRole{}}},
		{"unknown_role", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/a", AllowedRoles: []PrincipalRole{RoleUnknown}}},
		{"blank_role", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/a", AllowedRoles: []PrincipalRole{""}}},
		{"bogus_role", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/a", AllowedRoles: []PrincipalRole{"admin"}}},
		{"empty_method", RouteACLRule{Method: "", Path: "/api/demo/a", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"lowercase_method", RouteACLRule{Method: "get", Path: "/api/demo/a", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"wildcard_method", RouteACLRule{Method: "*", Path: "/api/demo/a", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"neither_path_nor_prefix", RouteACLRule{Method: http.MethodGet, AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"both_path_and_prefix", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/a", PathPrefix: "/api/demo/", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"non_api_path", RouteACLRule{Method: http.MethodGet, Path: "/files/demo", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"root_api_prefix", RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"prefix_without_slash", RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/demo", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"path_with_trailing_slash", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"top_level_placeholder", RouteACLRule{Method: http.MethodGet, Path: "/api/{anything}", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"empty_placeholder", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/{}", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"bad_placeholder_chars", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/{id!}", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"unclosed_placeholder", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/{id", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"path_traversal", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/../other", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"double_slash", RouteACLRule{Method: http.MethodGet, Path: "/api/demo//items", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"wildcard_char", RouteACLRule{Method: http.MethodGet, Path: "/api/demo/*", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"prefix_with_braces", RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/demo/{id}/", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"widen_coordinator_agent", RouteACLRule{Method: http.MethodGet, Path: "/api/coordinator/extra", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"widen_coordinator_prefix", RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/coordinator/", AllowedRoles: []PrincipalRole{RoleOperator, RoleConnector}}},
		{"widen_ingest_agent", RouteACLRule{Method: http.MethodPost, Path: "/api/ingest", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"widen_git_merge", RouteACLRule{Method: http.MethodPost, Path: "/api/git/merge", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"widen_git_prefix", RouteACLRule{Method: http.MethodPost, PathPrefix: "/api/git/", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"widen_decisions_template", RouteACLRule{Method: http.MethodPost, Path: "/api/decisions/{kind}", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"widen_runners", RouteACLRule{Method: http.MethodGet, Path: "/api/runners", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"widen_runners_sub", RouteACLRule{Method: http.MethodPost, Path: "/api/runners/{id}/stop", AllowedRoles: []PrincipalRole{RoleConnector}}},
		{"widen_pair", RouteACLRule{Method: http.MethodPost, Path: "/api/pair/start", AllowedRoles: []PrincipalRole{RoleAgent}}},
		{"widen_sync_snapshot", RouteACLRule{Method: http.MethodGet, Path: "/api/sync/snapshot", AllowedRoles: []PrincipalRole{RoleAgent}}},
	}

	for _, tc := range invalidRules {
		t.Run(tc.name, func(t *testing.T) {
			reg := NewRouteRegistry()
			if err := reg.RegisterACL(tc.rule); err == nil {
				t.Fatalf("expected RegisterACL(%+v) to fail, got nil", tc.rule)
			}
			if got := reg.Rules(); len(got) != 0 {
				t.Fatalf("failed registration must leave registry empty, got %+v", got)
			}
		})
	}

	// Operator-only extension under /api/coordinator/ is permitted (does not weaken boundary).
	reg := NewRouteRegistry()
	if err := reg.RegisterACL(RouteACLRule{
		Method:       http.MethodGet,
		Path:         "/api/coordinator/custom",
		AllowedRoles: []PrincipalRole{RoleOperator},
	}); err != nil {
		t.Fatalf("operator-only coordinator route should be allowed, got: %v", err)
	}
}

func TestRouteRegistryConflictAndHookValidation(t *testing.T) {
	t.Parallel()
	reg := NewRouteRegistry()

	// Register baseline non-overlapping rules.
	baseline := []RouteACLRule{
		{Method: http.MethodGet, Path: "/api/widgets", AllowedRoles: []PrincipalRole{RoleOperator, RoleAgent}},
		{Method: http.MethodPost, Path: "/api/widgets", AllowedRoles: []PrincipalRole{RoleOperator}},
		{Method: http.MethodGet, Path: "/api/widgets/{id}", AllowedRoles: []PrincipalRole{RoleAgent}},
		{Method: http.MethodGet, Path: "/api/widgets/{id}/audit", AllowedRoles: []PrincipalRole{RoleOperator}},
		{Method: http.MethodGet, PathPrefix: "/api/metrics/", AllowedRoles: []PrincipalRole{RoleOperator, RoleAgent}},
	}
	for _, r := range baseline {
		if err := reg.RegisterACL(r); err != nil {
			t.Fatalf("baseline RegisterACL(%+v) failed: %v", r, err)
		}
	}

	conflicts := []struct {
		name string
		rule RouteACLRule
	}{
		{"dup_exact", RouteACLRule{Method: http.MethodGet, Path: "/api/widgets", AllowedRoles: []PrincipalRole{RoleOperator}}},
		{"dup_param_renamed", RouteACLRule{Method: http.MethodGet, Path: "/api/widgets/{itemID}", AllowedRoles: []PrincipalRole{RoleOperator}}},
		{"static_overlaps_param", RouteACLRule{Method: http.MethodGet, Path: "/api/widgets/summary", AllowedRoles: []PrincipalRole{RoleOperator}}},
		{"dup_prefix", RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/metrics/", AllowedRoles: []PrincipalRole{RoleOperator}}},
		{"nested_prefix", RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/metrics/cpu/", AllowedRoles: []PrincipalRole{RoleOperator}}},
		{"path_under_prefix", RouteACLRule{Method: http.MethodGet, Path: "/api/metrics/cpu", AllowedRoles: []PrincipalRole{RoleOperator}}},
		{"param_under_prefix", RouteACLRule{Method: http.MethodGet, Path: "/api/metrics/{name}", AllowedRoles: []PrincipalRole{RoleOperator}}},
		{"prefix_over_existing_paths", RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/widgets/", AllowedRoles: []PrincipalRole{RoleOperator}}},
	}
	for _, tc := range conflicts {
		if err := reg.RegisterACL(tc.rule); err == nil {
			t.Errorf("%s: expected conflict error for %+v, got nil", tc.name, tc.rule)
		}
	}

	// Hook registration validation & duplicate rejection.
	if err := reg.RegisterAPI("", func(huma.API, *App) {}); err == nil {
		t.Error("expected error for empty API hook name")
	}
	if err := reg.RegisterAPI(" padded ", func(huma.API, *App) {}); err == nil {
		t.Error("expected error for padded API hook name")
	}
	if err := reg.RegisterAPI("nil-api", nil); err == nil {
		t.Error("expected error for nil API mount")
	}
	if err := reg.RegisterAPI("feat-a", func(huma.API, *App) {}); err != nil {
		t.Fatalf("unexpected error registering feat-a: %v", err)
	}
	if err := reg.RegisterAPI("feat-a", func(huma.API, *App) {}); err == nil {
		t.Error("expected duplicate API hook error")
	}
	if err := reg.RegisterMux("", func(*http.ServeMux, *App) {}); err == nil {
		t.Error("expected error for empty mux hook name")
	}
	if err := reg.RegisterMux("nil-mux", nil); err == nil {
		t.Error("expected error for nil mux mount")
	}
	if err := reg.RegisterMux("mux-a", func(*http.ServeMux, *App) {}); err != nil {
		t.Fatalf("unexpected error registering mux-a: %v", err)
	}
	if err := reg.RegisterMux("mux-a", func(*http.ServeMux, *App) {}); err == nil {
		t.Error("expected duplicate mux hook error")
	}
}

func TestRouteRegistryDeterministicOrderAndPanics(t *testing.T) {
	t.Run("sorted_mount_order_and_immutable_roles", func(t *testing.T) {
		reg := NewRouteRegistry()
		var apiOrder, muxOrder []string
		for _, name := range []string{"zeta", "alpha", "mid"} {
			n := name
			if err := reg.RegisterAPI(n, func(huma.API, *App) { apiOrder = append(apiOrder, n) }); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"z-mux", "a-mux", "m-mux"} {
			n := name
			if err := reg.RegisterMux(n, func(*http.ServeMux, *App) { muxOrder = append(muxOrder, n) }); err != nil {
				t.Fatal(err)
			}
		}

		api := humachi.New(chi.NewRouter(), huma.DefaultConfig("test", "1.0.0"))
		mux := http.NewServeMux()
		reg.ApplyRoutes(api, mux, nil)
		if !slices.Equal(apiOrder, []string{"alpha", "mid", "zeta"}) {
			t.Fatalf("apiOrder = %v, want [alpha mid zeta]", apiOrder)
		}
		if !slices.Equal(muxOrder, []string{"a-mux", "m-mux", "z-mux"}) {
			t.Fatalf("muxOrder = %v, want [a-mux m-mux z-mux]", muxOrder)
		}
		if !slices.Equal(reg.APINames(), []string{"alpha", "mid", "zeta"}) {
			t.Fatalf("APINames = %v", reg.APINames())
		}
		if !slices.Equal(reg.MuxNames(), []string{"a-mux", "m-mux", "z-mux"}) {
			t.Fatalf("MuxNames = %v", reg.MuxNames())
		}

		// Mutating caller's AllowedRoles slice must not mutate registry state.
		roles := []PrincipalRole{RoleAgent, RoleAgent}
		if err := reg.RegisterACL(RouteACLRule{
			Method:       http.MethodGet,
			Path:         "/api/order/check",
			AllowedRoles: roles,
		}); err != nil {
			t.Fatal(err)
		}
		roles[0] = RoleOperator
		if allowed, matched := reg.Authorize(RoleOperator, http.MethodGet, "/api/order/check"); !matched || allowed {
			t.Fatalf("caller slice mutation leaked into ACL: allowed=%v matched=%v", allowed, matched)
		}
		if allowed, matched := reg.Authorize(RoleAgent, http.MethodGet, "/api/order/check"); !matched || !allowed {
			t.Fatalf("agent should remain allowed: allowed=%v matched=%v", allowed, matched)
		}

		// Reset restores strict deny-by-default.
		reg.Reset()
		if allowed, matched := reg.Authorize(RoleAgent, http.MethodGet, "/api/order/check"); allowed || matched {
			t.Fatalf("after Reset expected (false,false), got (%v,%v)", allowed, matched)
		}
	})

	t.Run("package_helpers_panic_fail_closed", func(t *testing.T) {
		saved := defaultRouteRegistry
		defaultRouteRegistry = NewRouteRegistry()
		t.Cleanup(func() { defaultRouteRegistry = saved })
		assertPanics := func(label string, fn func()) {
			t.Helper()
			defer func() {
				if recover() == nil {
					t.Fatalf("%s: expected panic, got none", label)
				}
			}()
			fn()
		}
		assertPanics("empty_roles", func() {
			RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/panic/test"})
		})
		assertPanics("nil_api_mount", func() {
			RegisterFeatureAPI("bad-api", nil)
		})
		assertPanics("nil_mux_mount", func() {
			RegisterFeatureMux("bad-mux", nil)
		})
		RegisterRouteACL(RouteACLRule{
			Method:       http.MethodGet,
			Path:         "/api/panic/once",
			AllowedRoles: []PrincipalRole{RoleAgent},
		})
		assertPanics("duplicate_acl", func() {
			RegisterRouteACL(RouteACLRule{
				Method:       http.MethodGet,
				Path:         "/api/panic/once",
				AllowedRoles: []PrincipalRole{RoleOperator},
			})
		})
	})

	t.Run("mux_dispatch_ignores_broad_patterns", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		})
		mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		})
		nextCalled := false
		mw := routes.DispatchMiddleware(mux)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			nextCalled = true
			w.WriteHeader(http.StatusOK)
		}))
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/api/state", nil))
		if !nextCalled || rec.Code != http.StatusOK {
			t.Fatalf("broad mux patterns must not hijack /api/state: nextCalled=%v code=%d", nextCalled, rec.Code)
		}
	})
}
