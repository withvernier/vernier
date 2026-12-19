package knowledge

import (
	"context"
	"net/http"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func TestSearchRejectsInvalidInputBeforeOpeningRepo(t *testing.T) {
	svc := SearchService{Repo: func() (gitcheck.Repository, bool) {
		t.Fatal("unexpected repository access")
		return gitcheck.Repository{}, false
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if res, code := svc.Search(ctx, "query"); code != http.StatusForbidden || res.Status != rag.StatusAccessUnknown {
		t.Fatalf("canceled search returned %d %+v", code, res)
	}
	if res, code := svc.SearchRaw(t.Context(), []byte("{")); code != http.StatusBadRequest || res.Status != rag.StatusBadQuery {
		t.Fatalf("malformed query returned %d %+v", code, res)
	}
}

func TestSearchRepositoryBranchSelection(t *testing.T) {
	base := func() string { return "main" }
	for _, tc := range []struct{ active, key, branch, want string }{
		{"feature", "one", "main", "feature"},
		{"feature", "one", "release", "feature"},
		{"main", "one", "release", "release"},
		{"feature", "other", "main", "main"},
		{"main", "one", "", "main"},
	} {
		active := func() (gitcheck.Repository, bool) { return gitcheck.Repository{Key: tc.key, Branch: tc.active}, true }
		got := selectSearchRepo(gitcheck.Repository{Key: "one", Branch: tc.branch}, active, base)
		if got.Branch != tc.want {
			t.Errorf("%+v resolved to %q", tc, got.Branch)
		}
	}
}
