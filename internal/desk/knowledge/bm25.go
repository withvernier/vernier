package knowledge

import (
	"context"
	"slices"

	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

type bm25Key struct {
	project, path, branch, sha, scope string
}

type bm25Entry struct {
	key    bm25Key
	index  *rag.BM25Index
	issues []SearchIssue
}

// BM25 keeps one read-only index per project cache. Local shadow files never
// participate: the index, URI scope and diagnostics describe a Git snapshot.
func (c *Cache) BM25(ctx context.Context, repo gitcheck.Repository, scope string) (*rag.BM25Index, []SearchIssue, bool) {
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil || sha == "" {
		return nil, nil, false
	}
	key := bm25Key{project: repo.Key, path: repo.Path, branch: repo.Branch, sha: sha, scope: scope}
	c.mu.Lock()
	cached := c.bm25
	c.mu.Unlock()
	if cached.key == key && cached.index != nil {
		return cached.index, slices.Clone(cached.issues), cached.index.Len() > 0
	}

	const partial = "Расширенный локальный индекс (docs/changes/README) недоступен; индексирован только базовый каталог OpenSpec/ADR."
	files, issues, err := indexDocuments(ctx, repo, sha, partial)
	if err != nil || len(files) == 0 {
		return nil, nil, false
	}
	index := rag.NewBM25IndexFromFiles(files, scope, sha)
	if index.Len() == 0 {
		return nil, nil, false
	}

	c.mu.Lock()
	c.bm25 = bm25Entry{key: key, index: index, issues: slices.Clone(issues)}
	c.mu.Unlock()
	return index, issues, true
}
