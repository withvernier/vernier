package search_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func TestSearchOriginPinnedBytes(t *testing.T) {
	repo, head := seedSearchGitRepo(t)
	a := &App{project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	scope := a.search().FallbackScope()
	idx, _, ok := a.search().BM25Index(t.Context(), scope)
	if !ok {
		t.Fatal("missing local index")
	}
	res, err := rag.SearchBM25(idx, scope, rag.BackendLocalBM25, "inbox", "")
	if err != nil || len(res.Hits) != 1 {
		t.Fatal(err, res)
	}
	path := "docs/adr/ADR-0004-inbox-recovery.md"
	if err := os.WriteFile(filepath.Join(repo.Path, path), []byte("revision two"), 0644); err != nil {
		t.Fatal(err)
	}
	if p, err := exec.Command("git", "-C", repo.Path, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-am", "change").CombinedOutput(); err != nil {
		t.Fatal(err, string(p))
	}
	out := a.search().Finalize(t.Context(), res)
	if out.GitRef.SHA != head || !out.GitRef.Refs[0].Verified || out.GitRef.Refs[0].Path != path || out.Hits[0].Verification != "verified" {
		t.Fatalf("lost indexed revision: %+v", out)
	}
	other, _ := seedSearchGitRepo(t)
	b := &App{project: other.Key, repos: map[string]gitcheck.Repository{other.Key: other}}
	if got := b.search().Finalize(t.Context(), res); got.GitRef.Refs[0].Verified {
		t.Fatal("other repository verified")
	}
	res.Hits[0].Digest = "wrong"
	if got := a.search().Finalize(t.Context(), res); got.GitRef.Refs[0].Verified || got.GitRef.Status != "unverified" {
		t.Fatal("bad digest verified")
	}
}
