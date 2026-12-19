package knowledge

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"vernier/internal/gitcheck"
)

func TestGitPreviewRejectsAmbiguousPathBeforeOpeningRepo(t *testing.T) {
	preview := GitPreview{Repo: func() (gitcheck.Repository, bool) {
		t.Fatal("unexpected repository access")
		return gitcheck.Repository{}, false
	}}
	for _, query := range []string{"path=a&path=b", "path=.GiT/config", "path=../README.md", "path=dir%5Cfile", "path=a%00b"} {
		rec := httptest.NewRecorder()
		preview.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, GitFilePreviewPath+"?"+query, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%q returned %d", query, rec.Code)
		}
	}
}
