package knowledge

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRAGRejectsInvalidRequestsBeforeRuntimeAccess(t *testing.T) {
	h := RAGHandler{}
	for _, tc := range []struct {
		name   string
		target string
		handle http.HandlerFunc
	}{
		{"search", "/api/rag/search?q=text&limit=0", h.Search},
		{"read", "/api/rag/read?uri=doc&max_bytes=0", h.Read},
		{"model", "/api/rag/models/pull", h.PullModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.target, strings.NewReader(`{"role":"invalid"}`))
			tc.handle(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
