package desk

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/viking"
)

func normalizeSearchBranch(branch string) string {
	return strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/")
}

func (a *App) activeSearchRepo() (gitcheck.Repository, bool) {
	repo, ok := a.searchRepo()
	if !ok {
		return gitcheck.Repository{}, false
	}
	return a.resolveHybridSearchRepo(repo), true
}

func (a *App) resolveHybridSearchRepo(repo gitcheck.Repository) gitcheck.Repository {
	if activeRepo, ok := a.activeRepo(); ok && activeRepo.Key == repo.Key && activeRepo.Branch != "" {
		curBranch := normalizeSearchBranch(repo.Branch)
		baseBranch := normalizeSearchBranch(a.baseBranch())
		activeBranch := normalizeSearchBranch(activeRepo.Branch)
		if activeBranch != baseBranch || curBranch == "" || curBranch == baseBranch {
			return activeRepo
		}
	}
	return repo
}

func mergeTrigramFallback(merged map[chunkKey]viking.RankedCandidate, loadedChunks []viking.Chunk, query string, lexicalCount int) {
	nextRank := lexicalCount + 1
	for _, tc := range viking.RankUnicodeTrigrams(loadedChunks, query, hybridCandidateLimit) {
		key := chunkKey{path: tc.Chunk.Path, index: tc.Chunk.ChunkIndex}
		if _, exists := merged[key]; exists {
			continue
		}
		tc.LexicalRank = nextRank
		nextRank++
		merged[key] = tc
	}
}

func (a *App) hasIndexedChunksForBranch(ctx context.Context, repoKey, branch, sha string) (bool, error) {
	q := dbgen.New(a.db)
	normBranch := normalizeSearchBranch(branch)
	if normBranch != "" {
		exists, err := q.SearchHasIndexedChunksByBranch(ctx, dbgen.SearchHasIndexedChunksByBranchParams{
			RepoKey:   repoKey,
			Branch:    normBranch,
			CommitSha: sha,
		})
		if err != nil || exists {
			return exists, err
		}
	}
	return q.SearchHasIndexedChunks(ctx, dbgen.SearchHasIndexedChunksParams{
		RepoKey:   repoKey,
		CommitSha: sha,
	})
}

func (a *App) replaceBranchSearchChunks(ctx context.Context, repoKey, branch string, copyRows []dbgen.SearchCopyChunksParams) error {
	normBranch := normalizeSearchBranch(branch)
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := q.SearchDeleteChunksByRepoBranch(ctx, dbgen.SearchDeleteChunksByRepoBranchParams{
			RepoKey: repoKey,
			Branch:  normBranch,
		}); err != nil {
			return err
		}
		_, err := q.SearchCopyChunks(ctx, copyRows)
		return err
	})
}
