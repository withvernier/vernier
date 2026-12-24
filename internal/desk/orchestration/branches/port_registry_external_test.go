package branches_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/branches"
)

func TestPortRegistryExternalStrip(t *testing.T) {
	identityHeaders := []string{"X-VRN-Repo-Full-Name", "X-VRN-Project-ID", "X-VRN-Repo-Hash"}
	assertNoIdentity := func(t *testing.T, headers http.Header) {
		t.Helper()
		for name := range headers {
			for _, identity := range identityHeaders {
				if strings.EqualFold(name, identity) {
					t.Errorf("response exposes %s", name)
				}
			}
		}
	}

	for _, tc := range []struct {
		name   string
		svc    *branches.Service
		write  http.HandlerFunc
		status int
	}{
		{
			name: "explicit error", svc: &branches.Service{Project: "internal"},
			write:  func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "denied", http.StatusForbidden) },
			status: http.StatusForbidden,
		},
		{
			name: "implicit success", svc: &branches.Service{Project: "internal"},
			write:  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) },
			status: http.StatusOK,
		},
		{
			name: "stream flush", svc: &branches.Service{},
			write:  func(w http.ResponseWriter, _ *http.Request) { w.(http.Flusher).Flush() },
			status: http.StatusOK,
		},
		{
			name:   "handler returns without writing",
			write:  func(http.ResponseWriter, *http.Request) {},
			status: http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := tc.svc.WithProjectIdentityHeader(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assertNoIdentity(t, w.Header())
				for _, name := range identityHeaders {
					w.Header().Add(name, "downstream")
					w.Header()[strings.ToLower(name)] = []string{"noncanonical"}
				}
				w.Header().Set("Cache-Control", "no-store")
				tc.write(w, r)
			}))
			ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: "external_consumer"})
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/mcp", nil)
			rec := httptest.NewRecorder()
			for _, name := range identityHeaders {
				rec.Header().Set(name, "upstream")
			}
			handler.ServeHTTP(rec, req)
			res := rec.Result()
			defer res.Body.Close()
			assertNoIdentity(t, res.Header)
			if res.StatusCode != tc.status || res.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("response status = %d, headers = %v", res.StatusCode, res.Header)
			}
			if tc.name == "stream flush" && !rec.Flushed {
				t.Error("response was not flushed")
			}
		})
	}

	t.Run("internal principal keeps identity", func(t *testing.T) {
		svc := &branches.Service{Project: "internal"}
		handler := svc.WithProjectIdentityHeader(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleAgent})
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/mcp", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		res := rec.Result()
		defer res.Body.Close()
		if got := res.Header.Get("X-VRN-Project-ID"); got != "internal" {
			t.Errorf("X-VRN-Project-ID = %q, want %q", got, "internal")
		}
	})
}
