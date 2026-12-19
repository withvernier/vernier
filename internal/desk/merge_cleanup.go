package desk

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

// Remember which directory, if any, belonged to each source before the
// merge. A moving or newly attached worktree is never a cleanup target.
type cleanupPins map[string]gitcheck.WorktreeEntry

func captureCleanupPins(ctx context.Context, repoPath string) cleanupPins {
	return cleanupPins(merge.CaptureCleanupPins(ctx, repoPath))
}

func (pins cleanupPins) forSource(branch, sha, syncHead string) gitcheck.WorktreeEntry {
	return merge.CleanupPins(pins).ForSource(branch, sha, syncHead)
}

// activeWorkRunProtections queries Desk's active work_runs via sqlc-generated dbgen
// and returns canonical protected paths and branch names. Fails closed on DB error.
func (a *App) activeWorkRunProtections(ctx context.Context) (map[string]bool, map[string]bool, error) {
	if a == nil || a.db == nil {
		return nil, nil, errors.New("база данных недоступна для проверки активных запусков")
	}
	rows, err := dbgen.New(a.db).HookListActiveBindings(ctx, dbgen.HookListActiveBindingsParams{})
	if err != nil {
		return nil, nil, err
	}
	paths := make(map[string]bool, len(rows))
	branches := make(map[string]bool, len(rows))
	for _, r := range rows {
		if root := strings.TrimSpace(r.Root); root != "" {
			paths[canonicalCleanupPath(root)] = true
		}
		if br := normalizeCleanupBranch(r.Branch); br != "" {
			branches[br] = true
		}
	}
	return paths, branches, nil
}

// The only allowed target is the reviewed source at its exact tip and
// original path. Ancestry alone never authorizes cleaning a sibling branch.
func (a *App) cleanupMergedWorktree(ctx context.Context, repoPath, sourceBranch, targetBranch string, pin gitcheck.WorktreeEntry) (cleanedWorktree, cleanedBranch, warning string) {
	paths, branches, err := a.activeWorkRunProtections(ctx)
	if err != nil {
		return "", "", fmt.Sprintf("не удалось проверить активные запуски перед очисткой worktree: %v", err)
	}
	return cleanupMergedWorktreesWithProtected(ctx, repoPath, sourceBranch, targetBranch, paths, branches, pin)
}

func cleanupMergedWorktreesWithProtected(ctx context.Context, repoPath, sourceBranch, targetBranch string, paths, branches map[string]bool, pin gitcheck.WorktreeEntry) (string, string, string) {
	return merge.CleanupMergedWorktreesWithProtected(ctx, repoPath, sourceBranch, targetBranch, paths, branches, pin)
}

func canonicalCleanupPath(p string) string { return merge.CanonicalCleanupPath(p) }

func normalizeCleanupBranch(raw string) string {
	return strings.TrimPrefix(strings.TrimSpace(raw), "refs/heads/")
}
func runCleanupGit(ctx context.Context, dir string, args ...string) (string, error) {
	return merge.RunCleanupGit(ctx, dir, args...)
}
