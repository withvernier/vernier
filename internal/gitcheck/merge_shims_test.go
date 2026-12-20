package gitcheck

import (
	"context"

	"vernier/internal/gitcheck/merge"
)

const maxDirtyPaths = merge.MaxDirtyPaths

var (
	clearBatchDryRunCache = merge.ClearBatchDryRunCache
	lookupBatchDryRun     = merge.LookupBatchDryRun
	parseDirtyPaths       = merge.ParseDirtyPaths
)

func batchDryRunKey(r Repository, targetHead string, plans []Integration) string {
	return merge.BatchDryRunKey(r.merge(), targetHead, plans)
}

func (r Repository) updateTargetBatchTo(ctx context.Context, plans []Integration, targetHead, newHead string, updateCheckout bool, reflogMsg string) error {
	return r.merge().UpdateTargetBatchTo(ctx, plans, targetHead, newHead, updateCheckout, reflogMsg)
}

func (r Repository) sameReviewedTree(ctx context.Context, accepted, target, tip string) bool {
	return r.merge().SameReviewedTree(ctx, accepted, target, tip)
}

func (r Repository) updateTarget(ctx context.Context, plan Integration) error {
	return r.merge().UpdateTarget(ctx, plan)
}

func (r Repository) directTip(ctx context.Context, branch string) (string, error) {
	return r.merge().DirectTip(ctx, branch)
}

func (r Repository) branchHead(ctx context.Context, branch string) (string, error) {
	return r.merge().BranchHead(ctx, branch)
}
