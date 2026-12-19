package knowledge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func TestResearchInvalidRequestDoesNotTouchCacheOrTaint(t *testing.T) {
	h := ResearchHandler{Service: ResearchService{Queries: &dbgen.Queries{}}, RecordTaint: func(context.Context, int64, string, string) { t.Fatal("taint recorded before validation") }}
	for _, tc := range []struct {
		body string
		want int
	}{
		{"{", http.StatusBadRequest},
		{`{"query":"   "}`, http.StatusBadRequest},
		{`{"query":"Go","sources":["invalid-source"]}`, http.StatusBadRequest},
		{strings.Repeat("x", deskkit.MaxAPIBodyBytes+1), http.StatusRequestEntityTooLarge},
	} {
		rec := httptest.NewRecorder()
		h.Search(rec, httptest.NewRequest(http.MethodPost, "/api/agent/research/search", strings.NewReader(tc.body)))
		if rec.Code != tc.want || rec.Header().Get("Content-Type") != "application/problem+json" {
			t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
		}
	}
}
