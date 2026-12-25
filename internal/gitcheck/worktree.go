package gitcheck

import (
	"context"
	"strings"
	"time"

	"vernier/internal/gitcheck/worktree"
)

// DefaultMergedWorktreeMaxAge is the minimal retention window before merged managed worktrees become GC candidates.
const DefaultMergedWorktreeMaxAge = worktree.DefaultMergedWorktreeMaxAge

// WorktreeEntry describes a Git worktree and its audit classification state.
type WorktreeEntry = worktree.WorktreeEntry

// WorktreeAuditResult summarizes stale-worktree classification results.
type WorktreeAuditResult = worktree.WorktreeAuditResult

// WorktreePruneError records one failed worktree removal during pruning.
type WorktreePruneError = worktree.WorktreePruneError

// WorktreePruneResult summarizes safe worktree pruning results.
type WorktreePruneResult = worktree.WorktreePruneResult

// StaleWorktreeGCOptions configures server-side GC of stale ephemeral worktrees and branches.
type StaleWorktreeGCOptions = worktree.StaleWorktreeGCOptions

// StaleWorktreeGCReport summarizes the result of PruneStaleWorktrees.
type StaleWorktreeGCReport = worktree.StaleWorktreeGCReport

// PruneStaleWorktrees garbage-collects stale coord-*/runner-* worktrees and optional merged ephemeral branches.
func PruneStaleWorktrees(ctx context.Context, repoRoot string, opts StaleWorktreeGCOptions) (StaleWorktreeGCReport, error) {
	return worktree.PruneStaleWorktrees(ctx, repoRoot, opts)
}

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

// PruneStaleWorktrees garbage-collects stale ephemeral worktrees and optional merged branches for this repository.
func (r Repository) PruneStaleWorktrees(ctx context.Context, opts StaleWorktreeGCOptions) (StaleWorktreeGCReport, error) {
	if strings.TrimSpace(opts.TargetBranch) == "" {
		opts.TargetBranch = r.Branch
	}
	return worktree.PruneStaleWorktrees(ctx, r.Path, opts)
}
