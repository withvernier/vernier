package gitcheck

import "context"

// CheckTarget rejects a dirty checkout on the target branch or another worktree holding it.
func (r Repository) CheckTarget(ctx context.Context) error {
	return r.merge().CheckTarget(ctx)
}

// MergeLockPath returns the per-repository flock file path inside the shared Git common dir.
func (r Repository) MergeLockPath(ctx context.Context) (string, error) {
	return r.merge().MergeLockPath(ctx)
}

// FastForward advances the target branch to plan.SHA under the repository merge lock.
func (r Repository) FastForward(ctx context.Context, plan Integration) error {
	return r.merge().FastForward(ctx, plan)
}
