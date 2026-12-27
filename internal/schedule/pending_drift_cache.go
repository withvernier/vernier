package schedule

import (
	"context"
	"strings"

	"vernier/internal/gitcheck"
)

// warmStackBaseDriftCache derives stackBase.SHA incrementally from the cached
// target branch HEAD inside driftCache so stacked parts reuse main's 1-pass
// deletion history instead of rescanning the full repository log.
func warmStackBaseDriftCache(
	ctx context.Context,
	s Snapshot,
	t Task,
	r gitcheck.Repository,
	stackBase *StackBase,
	headCache TargetHeadCache,
	driftCache *gitcheck.PlanDriftCache,
) {
	if driftCache == nil || stackBase == nil || strings.TrimSpace(stackBase.SHA) == "" || len(stackBase.ExtraParents) > 0 {
		return
	}
	baseHead := ResolveTargetHead(ctx, s, t, headCache)
	if baseHead == "" || baseHead == stackBase.SHA {
		return
	}
	_ = driftCache.WarmDerivedHead(ctx, r, baseHead, stackBase.SHA)
}

func isInactiveBranchTask(s Snapshot, t Task) bool {
	activeBranch := strings.TrimSpace(s.ActiveBranch)
	taskBranch := strings.TrimSpace(t.Branch)
	return activeBranch != "" && taskBranch != "" && taskBranch != activeBranch
}
