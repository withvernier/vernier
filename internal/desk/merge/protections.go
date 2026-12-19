package merge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

// activeWorkRunProtections queries Desk's active work_runs via sqlc-generated dbgen
// and returns canonical protected paths and branch names. Fails closed on DB error.
func activeWorkRunProtections(ctx context.Context, queries *dbgen.Queries) (map[string]bool, map[string]bool, error) {
	if queries == nil {
		return nil, nil, errors.New("база данных недоступна для проверки активных запусков")
	}
	rows, err := queries.HookListActiveBindings(ctx, dbgen.HookListActiveBindingsParams{})
	if err != nil {
		return nil, nil, err
	}
	paths := make(map[string]bool, len(rows))
	branches := make(map[string]bool, len(rows))
	for _, r := range rows {
		if root := strings.TrimSpace(r.Root); root != "" {
			paths[CanonicalCleanupPath(root)] = true
		}
		if br := normalizeCleanupBranch(r.Branch); br != "" {
			branches[br] = true
		}
	}
	return paths, branches, nil
}

// The only allowed target is the reviewed source at its exact tip and
// original path. Ancestry alone never authorizes cleaning a sibling branch.
func CleanupMergedWorktree(ctx context.Context, queries *dbgen.Queries, repoPath, sourceBranch, targetBranch string, pin gitcheck.WorktreeEntry) (cleanedWorktree, cleanedBranch, warning string) {
	paths, branches, err := activeWorkRunProtections(ctx, queries)
	if err != nil {
		return "", "", fmt.Sprintf("не удалось проверить активные запуски перед очисткой worktree: %v", err)
	}
	return CleanupMergedWorktreesWithProtected(ctx, repoPath, sourceBranch, targetBranch, paths, branches, pin)
}
