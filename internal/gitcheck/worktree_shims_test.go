package gitcheck

import (
	"context"
	"time"

	"vernier/internal/gitcheck/worktree"
)

var canonicalPath = worktree.CanonicalPath

func (r Repository) classifyStaleWorktrees(ctx context.Context, staleAfter time.Duration, now time.Time, cwd string, protected map[string]bool) (WorktreeAuditResult, error) {
	return worktree.ClassifyStaleWorktreesAt(ctx, r.cmd(), staleAfter, now, cwd, protected)
}

func (r Repository) pruneSafeWorktrees(ctx context.Context, staleAfter time.Duration, now time.Time, cwd string, protected map[string]bool) (WorktreePruneResult, error) {
	return worktree.PruneSafeWorktreesAt(ctx, r.cmd(), staleAfter, now, cwd, protected)
}
