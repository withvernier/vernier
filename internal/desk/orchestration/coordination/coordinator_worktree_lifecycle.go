package coordination

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

const priorPartWorktreeLookupLimit = 256

type worktreeRecycler interface {
	RecycleDispatchWorktree(ctx context.Context, repoKey, wtPath, branch string) bool
}

// WithSupervisorWorktreePoolSize overrides the bounded per-repository idle worktree pool capacity.
// A size <= 0 disables pooling so released worktrees are removed immediately.
func WithSupervisorWorktreePoolSize(size int) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		s.worktreePool = coord.NewWorktreePool(runnerWorktreeRuntime{}, size)
	}
}

// WorktreePool returns the supervisor's bounded worktree pool.
func (s *DeskCoordinatorSupervisor) WorktreePool() *coord.WorktreePool {
	if s == nil {
		return nil
	}
	return s.worktreePool
}

// RecycleDispatchWorktree returns a stopped/replaced coordinator worktree to the pool
// (or deletes it when the pool is full or disabled). Active worktrees are never touched.
func (s *DeskCoordinatorSupervisor) RecycleDispatchWorktree(ctx context.Context, repoKey, wtPath, branch string) bool {
	if s == nil || strings.TrimSpace(wtPath) == "" || strings.TrimSpace(branch) == "" {
		return false
	}
	if s.isWorktreeActive(wtPath) {
		return false
	}
	repo, err := s.ResolveDispatchRepo(repoKey)
	if err != nil {
		return false
	}
	if s.worktreePool != nil {
		return s.worktreePool.Release(ctx, repo.Path, wtPath, branch)
	}
	if coord.IsCoordinatorWorktreePath(repo.Path, wtPath, branch) {
		deskruntime.CleanupRunnerWorktreeContext(ctx, repo.Path, wtPath, branch)
	}
	return false
}

func (s *DeskCoordinatorSupervisor) acquireDispatchWorktree(
	ctx context.Context, q *dbgen.Queries, repo gitcheck.Repository, d CoordinatorDispatch, baseRef string,
) (wtPath, branch, baseSHA string, err error) {
	s.recyclePriorPartWorktrees(ctx, q, repo.Path, d)
	if s.worktreePool != nil {
		wtPath, branch, baseSHA, err = s.worktreePool.Acquire(ctx, repo, d.TaskKey, d.PartKey, d.ProfileID, baseRef)
	} else {
		wtPath, branch, baseSHA, err = CoordinatorWorktrees().Create(ctx, repo, d.TaskKey, d.PartKey, d.ProfileID, baseRef)
	}
	if err != nil {
		// Worktree Git diagnostics can lose the context error. Filesystem errors retain their cause.
		var pathErr *os.PathError
		if ctx.Err() == nil || errors.As(err, &pathErr) {
			s.recordLaunchBreakerFailure(err)
		}
		return "", "", "", err
	}
	if expectedSHA := strings.TrimSpace(d.StackBaseSHA); expectedSHA != "" && baseSHA != expectedSHA {
		deskruntime.CleanupRunnerWorktreeContext(ctx, repo.Path, wtPath, branch)
		err = fmt.Errorf("фактическая база worktree (%.7s) не совпадает с подтверждённой принятой основой (%.7s)", baseSHA, expectedSHA)
		s.recordLaunchBreakerFailure(err)
		return "", "", "", err
	}
	if deskruntime.PathsTouchWebUI(d.Paths) {
		deskruntime.ProvisionWorktreeNodeModules(ctx, repo.Path, wtPath)
	}
	return wtPath, branch, baseSHA, nil
}

func (s *DeskCoordinatorSupervisor) recyclePriorPartWorktrees(ctx context.Context, q *dbgen.Queries, repoPath string, d CoordinatorDispatch) {
	if s == nil || q == nil || strings.TrimSpace(repoPath) == "" || strings.TrimSpace(d.TaskKey) == "" || strings.TrimSpace(d.PartKey) == "" {
		return
	}
	rows, err := q.CoordinatorListDispatches(ctx, priorPartWorktreeLookupLimit)
	if err != nil {
		return
	}
	activePaths := s.activeWorktreePaths()
	for _, row := range rows {
		if row.ID == d.ID || !isActiveDispatchStatus(row.Status) {
			continue
		}
		if key := canonicalWorktreePath(row.WorktreePath); key != "" {
			activePaths[key] = struct{}{}
		}
	}
	seen := make(map[string]struct{})
	for _, row := range rows {
		if row.ID == d.ID || row.TaskKey != d.TaskKey || row.PartKey != d.PartKey {
			continue
		}
		if !isReplaceableDispatchStatus(row.Status) {
			continue
		}
		if strings.TrimSpace(row.WorktreePath) == "" || strings.TrimSpace(row.Branch) == "" {
			continue
		}
		wtKey := canonicalWorktreePath(row.WorktreePath)
		if wtKey == "" {
			continue
		}
		if _, busy := activePaths[wtKey]; busy {
			continue
		}
		if _, done := seen[wtKey]; done {
			continue
		}
		seen[wtKey] = struct{}{}
		if s.worktreePool != nil {
			if s.worktreePool.Contains(wtKey) {
				continue
			}
			s.worktreePool.Release(ctx, repoPath, row.WorktreePath, row.Branch)
			continue
		}
		if coord.IsCoordinatorWorktreePath(repoPath, row.WorktreePath, row.Branch) {
			deskruntime.CleanupRunnerWorktreeContext(ctx, repoPath, row.WorktreePath, row.Branch)
		}
	}
}

func (c *Engine) recycleReplacedDispatchWorktree(
	ctx context.Context, q *dbgen.Queries, sup CoordinatorSupervisor, prev dbgen.CoordinatorDispatch, newDispatchID int64,
) {
	if strings.TrimSpace(prev.WorktreePath) == "" || strings.TrimSpace(prev.Branch) == "" {
		return
	}
	if !isReplaceableDispatchStatus(prev.Status) && prev.Status != coordinator.DispatchStalled {
		return
	}
	targetKey := canonicalWorktreePath(prev.WorktreePath)
	if targetKey == "" {
		return
	}
	if q != nil {
		if active, err := q.CoordinatorListActiveDispatches(ctx); err == nil {
			for _, row := range active {
				if row.ID == newDispatchID || row.ID == prev.ID {
					continue
				}
				if canonicalWorktreePath(row.WorktreePath) == targetKey {
					return
				}
			}
		}
	}
	if recycler, ok := sup.(worktreeRecycler); ok {
		recycler.RecycleDispatchWorktree(ctx, prev.Repo, prev.WorktreePath, prev.Branch)
		return
	}
	repoKey := strings.TrimSpace(prev.Repo)
	if repoKey == "" && c.app != nil {
		repoKey = c.app.Project
	}
	if c.app != nil {
		if repo, ok := c.app.Repos[repoKey]; ok && coord.IsCoordinatorWorktreePath(repo.Path, prev.WorktreePath, prev.Branch) {
			deskruntime.CleanupRunnerWorktreeContext(ctx, repo.Path, prev.WorktreePath, prev.Branch)
		}
	}
}

func (s *DeskCoordinatorSupervisor) activeWorktreePaths() map[string]struct{} {
	out := make(map[string]struct{})
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ad := range s.active {
		if ad == nil {
			continue
		}
		if key := canonicalWorktreePath(ad.worktreePath); key != "" {
			out[key] = struct{}{}
		}
	}
	return out
}

func (s *DeskCoordinatorSupervisor) isWorktreeActive(wtPath string) bool {
	key := canonicalWorktreePath(wtPath)
	if key == "" || s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ad := range s.active {
		if ad != nil && canonicalWorktreePath(ad.worktreePath) == key {
			return true
		}
	}
	return false
}

func isActiveDispatchStatus(status string) bool {
	switch status {
	case coordinator.DispatchPendingConfirm, coordinator.DispatchQueued, coordinator.DispatchRunning, coordinator.DispatchStalled:
		return true
	default:
		return false
	}
}

func isReplaceableDispatchStatus(status string) bool {
	switch status {
	case coordinator.DispatchStopped, coordinator.DispatchFailed, coordinator.DispatchSkipped:
		return true
	default:
		return false
	}
}

func canonicalWorktreePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(trimmed)
}
