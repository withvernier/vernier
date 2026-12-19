package artifacts

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestContentPathRequiresNumericIDAndExactSuffix(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/review-artifacts/7/content":       true,
		"/api/review-artifacts//content":        false,
		"/api/review-artifacts/7/content/":      false,
		"/api/review-artifacts/-1/content":      false,
		"/api/review-artifacts/7/other/content": false,
	} {
		if got := IsContentPath(path); got != want {
			t.Errorf("%q matched=%t, want %t", path, got, want)
		}
	}
}

func TestMissingDatabaseReturnsUnavailable(t *testing.T) {
	var service *Service
	for _, handler := range []http.HandlerFunc{service.Create, service.List, service.Content} {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/api/review-artifacts", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}
}
