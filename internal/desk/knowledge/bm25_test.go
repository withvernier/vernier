package knowledge_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"vernier/internal/desk/knowledge"
)

func TestBM25CacheSnapshotIdentity(t *testing.T) {
	repo := indexRepo(t)
	sha := commitIndexDocs(t, repo, map[string]string{"README.md": "first"})
	indexGit(t, repo, "branch", "other")
	var c knowledge.Cache
	first, _, ok := c.BM25(t.Context(), repo, indexScope)
	if !ok {
		t.Fatal("missing initial index")
	}
	if doc, found := first.Get("README.md"); !found || doc.Version != sha || doc.Body != "first" {
		t.Fatalf("first: %+v", doc)
	}
	var independent knowledge.Cache
	if idx, _, ok := independent.BM25(t.Context(), repo, indexScope); !ok || idx == first {
		t.Fatal("independent caches shared an index")
	}
	other := repo
	other.Branch = "other"
	branch, _, ok := c.BM25(t.Context(), other, indexScope)
	if !ok || branch == first {
		t.Fatal("same SHA crossed branches")
	}
	other.Key = "second"
	project, _, ok := c.BM25(t.Context(), other, indexScope)
	if !ok || project == branch {
		t.Fatal("same SHA crossed projects")
	}
	other.Path = t.TempDir()
	indexGit(t, repo, "clone", "--local", "--no-hardlinks", "--template=", "--branch", other.Branch, repo.Path, other.Path)
	clone, _, ok := c.BM25(t.Context(), other, indexScope)
	if !ok || clone == project {
		t.Fatal("same SHA crossed checkouts")
	}
	const scope = "viking://resources/git/second/"
	scoped, _, ok := c.BM25(t.Context(), other, scope)
	if !ok || scoped == clone {
		t.Fatal("same SHA crossed scopes")
	}
	if _, found := scoped.Get(scope + "README.md"); !found {
		t.Fatal("wrong URI scope")
	}

	before, _, ok := c.BM25(t.Context(), repo, indexScope)
	if !ok {
		t.Fatal("missing main index")
	}
	next := commitIndexDocs(t, repo, map[string]string{"README.md": "next"})
	after, _, ok := c.BM25(t.Context(), repo, indexScope)
	if !ok || before == after {
		t.Fatal("stale index after commit")
	}
	if doc, found := after.Get("README.md"); !found || doc.Version != next || doc.Body != "next" {
		t.Fatalf("next: %+v", doc)
	}
	if doc, _ := before.Get("README.md"); doc.Version != sha || doc.Body != "first" {
		t.Fatal("new commit modified earlier snapshot")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if idx, _, ok := c.BM25(ctx, repo, indexScope); ok || idx != nil {
		t.Fatal("canceled read returned cached index")
	}
}

func TestBM25ConcurrentReadersOwnTheirIssues(t *testing.T) {
	repo := indexRepo(t)
	commitIndexDocs(t, repo, map[string]string{"README.md": "valid", "docs/bad.md": "\x00"})
	var c knowledge.Cache
	idx, issues, ok := c.BM25(t.Context(), repo, indexScope)
	if !ok || len(issues) != 1 {
		t.Fatalf("initial index: ok=%v issues=%v", ok, issues)
	}
	issues[0].Code = "changed"
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			cached, got, ok := c.BM25(t.Context(), repo, indexScope)
			if !ok || cached != idx || len(got) != 1 || got[0].Code != "local_index_skipped_docs" {
				t.Errorf("wrong index or shared diagnostics: ok=%v issues=%v", ok, got)
				return
			}
			got[0].Code = "private"
		})
	}
	wg.Wait()
}

func TestIndexSizeLimitAndEmptyCorpus(t *testing.T) {
	repo := indexRepo(t)
	body := "limit" + strings.Repeat(" ", knowledge.MaxLocalSearchDocBytes-len("limit"))
	sha := commitIndexDocs(t, repo, map[string]string{"README.md": body})
	var c knowledge.Cache
	idx, issues, ok := c.BM25(t.Context(), repo, indexScope)
	if !ok || idx.Len() != 1 || len(issues) > 0 {
		t.Fatal("document exactly at byte limit was dropped")
	}
	chunks, issues, err := knowledge.BuildHybridChunks(t.Context(), repo, sha, indexScope)
	if err != nil || len(chunks) == 0 || len(issues) > 0 {
		t.Fatalf("hybrid at limit: issues=%v err=%v", issues, err)
	}
	sha = commitIndexDocs(t, repo, map[string]string{"README.md": body + "x"})
	if idx, issues, ok := c.BM25(t.Context(), repo, indexScope); ok || idx != nil || len(issues) != 0 {
		t.Fatal("empty corpus returned BM25 index or diagnostics")
	}
	chunks, issues, err = knowledge.BuildHybridChunks(t.Context(), repo, sha, indexScope)
	if err != nil || len(chunks) > 0 || len(issues) != 1 || issues[0].Code != "local_index_skipped_docs" {
		t.Fatalf("empty corpus: issues=%v err=%v", issues, err)
	}
}
