package gitcheck

import (
	"context"
	"time"

	"vernier/internal/gitcheck/worktree"
)

// WorktreeEntry describes a Git worktree and its audit classification state.
type WorktreeEntry = worktree.WorktreeEntry

// WorktreeAuditResult summarizes stale-worktree classification results.
type WorktreeAuditResult = worktree.WorktreeAuditResult

// WorktreePruneError records one failed worktree removal during pruning.
type WorktreePruneError = worktree.WorktreePruneError

// WorktreePruneResult summarizes safe worktree pruning results.
type WorktreePruneResult = worktree.WorktreePruneResult

// WorktreeHead resolves only a branch registered to this repository at the supplied root.
func (r Repository) WorktreeHead(ctx context.Context, root, branch string) (string, error) {
	return worktree.WorktreeHead(ctx, r.cmd(), root, branch)
}

// Contains reports whether base is an ancestor of head.
func (r Repository) Contains(ctx context.Context, base, head string) bool {
	return r.cmd().Contains(ctx, base, head)
}

// ListWorktrees lists all registered worktrees for this repository.
func (r Repository) ListWorktrees(ctx context.Context) ([]WorktreeEntry, error) {
	return worktree.ListWorktrees(ctx, r.cmd())
}

// ClassifyStaleWorktrees inspects linked worktrees and splits them into SafeToPrune and NeedsAttention.
func (r Repository) ClassifyStaleWorktrees(ctx context.Context, staleAfter time.Duration, protected ...map[string]bool) (WorktreeAuditResult, error) {
	return worktree.ClassifyStaleWorktrees(ctx, r.cmd(), staleAfter, protected...)
}

// PruneSafeWorktrees removes linked worktrees classified as SafeToPrune.
func (r Repository) PruneSafeWorktrees(ctx context.Context, staleAfter time.Duration, protected ...map[string]bool) (WorktreePruneResult, error) {
	return worktree.PruneSafeWorktrees(ctx, r.cmd(), staleAfter, protected...)
}
