package desk

import (
	"context"
	"strings"

	"vernier/internal/desk/dbgen"
)

// Single, batch and pair merges all hold the same gate from the last
// snapshot check through the Git write. Never wait for a merge while
// holding a database lock. The losing return must refresh its snapshot.
func (a *App) guardMergeReturn(ctx context.Context) (func(), error) {
	repo, ok := a.repos[a.project]
	if !ok || repo.Path == "" {
		return nil, stale
	}
	gate := repoMergeGate(repo.Path)
	select {
	case gate <- struct{}{}:
	default:
		return nil, stale
	}
	unlock := func() { <-gate }
	// A merge may just have published its refs and not yet recorded proofs.
	// Reconcile before opening the return transaction, which rechecks rev.
	if err := a.observeGit(ctx); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

func (a *App) resolveReturnMergeSHATaskIDs(ctx context.Context, q *dbgen.Queries, rawRepo, rawSHA string) []string {
	repoKey := strings.TrimSpace(rawRepo)
	if repoKey == "" {
		repoKey = a.project
	}
	repo, ok := a.repos[repoKey]
	if !ok {
		return nil
	}
	sha := strings.TrimSpace(rawSHA)
	targetBranch := a.activeBranch()
	if targetBranch == "" {
		targetBranch = repo.Branch
	}
	rows, err := q.MergeListPendingRequestsByCommits(ctx, dbgen.MergeListPendingRequestsByCommitsParams{
		Repo: repo.Key, Branch: targetBranch, Commits: []string{sha},
	})
	if (err != nil || len(rows) == 0) && repo.Branch != "" && repo.Branch != targetBranch {
		rows, err = q.MergeListPendingRequestsByCommits(ctx, dbgen.MergeListPendingRequestsByCommitsParams{
			Repo: repo.Key, Branch: repo.Branch, Commits: []string{sha},
		})
	}
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.TaskID)
	}
	return out
}
