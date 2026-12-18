package desk

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLongRunningWriteRouteMatching(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodPost, "/api/coordinator/chief/wake", true},
		{http.MethodPost, "/api/coordinator/intake", true},
		{http.MethodPost, "/api/coordinator/intake/enqueue", true},
		{http.MethodPost, "/api/git/merge", true},
		{http.MethodPost, "/api/git/merge-batch", true},
		{http.MethodPost, "/api/coordinator/cards/42/decide", true},
		{http.MethodPost, "/p/proj-1/api/git/merge", true},
		{http.MethodPost, "/p/proj-1/api/git/merge-batch", true},
		{http.MethodPost, "/p/proj-1/api/coordinator/cards/99/decide", true},
		{http.MethodPost, "/p/proj-1/api/coordinator/chief/wake", true},
		{http.MethodGet, "/api/git/merge", false},
		{http.MethodGet, "/api/git/merge-batch", false},
		{http.MethodGet, "/api/state", false},
		{http.MethodPost, "/api/action", false},
		{http.MethodPost, "/api/check-write", false},
		{http.MethodPost, "/api/coordinator/cards//decide", false},
		{http.MethodPost, "/api/coordinator/cards/1/extra/decide", false},
		{http.MethodPost, "/p//api/git/merge", false},
	}
	for _, tc := range cases {
		if got := isLongRunningWriteRoute(tc.method, tc.path); got != tc.want {
			t.Errorf("isLongRunningWriteRoute(%q, %q) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestLongRunningWriteRouteMiddlewarePassesThrough(t *testing.T) {
	t.Parallel()
	called := false
	h := longRunningWriteDeadlineMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/git/merge", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !called || rec.Code != http.StatusOK {
		t.Fatalf("middleware failed: called=%v code=%d", called, rec.Code)
	}
}
