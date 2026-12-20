package coordination_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"vernier/internal/desk/onboarding"
)

func TestOperatorPostContracts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// Exercise handlers directly, so the outer route ACL cannot mask a missing
	// operator check or an incorrect per-operation limit.
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1.0.0"))
	app := &App{}
	onboarding.RegisterAPI(api, onboardingService(app))
	registerPRAPI(app, api)
	post := func(path, body string, role PrincipalRole) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req.WithContext(withPrincipal(req.Context(), Principal{Role: role})))
		return rec
	}
	large := "{}" + strings.Repeat(" ", maxAPIBodyBytes)
	for _, path := range []string{
		"/api/onboarding/setup-skills", "/api/onboarding/init-repo",
		"/api/onboarding/prepare-project", "/api/onboarding/dismiss",
		"/api/pr/publish", "/api/pr/sync", "/api/pr/remote/create", "/api/pr/remote/import-comments",
	} {
		if rec := post(path, "{}", RoleAgent); rec.Code != http.StatusForbidden {
			t.Errorf("%s: agent got %d, want 403", path, rec.Code)
		}
		if rec := post(path, large, RoleAgent); rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: oversized request got %d, want 413", path, rec.Code)
		}
	}
	// Re-encoding a typed request would silently discard the unknown field.
	for _, path := range []string{"/api/pr/remote/create", "/api/pr/remote/import-comments"} {
		rec := post(path, `{"unknown_field":true}`, RoleOperator)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Invalid JSON request body.") {
			t.Errorf("%s: strict decoder was bypassed, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}
}
