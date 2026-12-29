package coordination

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
	s.clearPendingWorktree(wtPath)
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
	s.PruneOrphanWorktrees(ctx, q, repo, 0)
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
	s.markWorktreePending(wtPath, branch)
	s.TriggerAutoDiskCleanupAsync()
	if expectedSHA := strings.TrimSpace(d.StackBaseSHA); expectedSHA != "" && baseSHA != expectedSHA {
		s.clearPendingWorktree(wtPath)
		if s.worktreePool != nil {
			s.worktreePool.Release(ctx, repo.Path, wtPath, branch)
		} else {
			deskruntime.CleanupRunnerWorktreeContext(ctx, repo.Path, wtPath, branch)
		}
		err = fmt.Errorf("фактическая база worktree (%.7s) не совпадает с подтверждённой принятой основой (%.7s)", baseSHA, expectedSHA)
		s.recordLaunchBreakerFailure(err)
		return "", "", "", err
	}
	if deskruntime.PathsTouchWebUI(d.Paths) {
		deskruntime.ProvisionWorktreeNodeModules(ctx, repo.Path, wtPath)
	}
	return wtPath, branch, baseSHA, nil
}

// PruneOrphanWorktrees safely removes orphaned .worktrees/coord-* directories in repo
// that are not tracked by any active dispatch, active work_run, unmerged completed dispatch,
// or idle WorktreePool slot.
func (s *DeskCoordinatorSupervisor) PruneOrphanWorktrees(
	ctx context.Context, q *dbgen.Queries, repo gitcheck.Repository, grace time.Duration,
) coord.PruneOrphansResult {
	if s == nil || q == nil || strings.TrimSpace(repo.Path) == "" {
		return coord.PruneOrphansResult{}
	}
	protectedPaths, protectedBranches, preserveUnmerged, err := s.collectWorktreeProtections(ctx, q)
	if err != nil {
		return coord.PruneOrphansResult{}
	}
	pool := s.worktreePool
	if pool == nil {
		pool = coord.NewWorktreePool(runnerWorktreeRuntime{}, 0)
	}
	return pool.PruneOrphans(ctx, repo.Path, coord.OrphanPruneOptions{
		ProtectedPaths:           protectedPaths,
		ProtectedBranches:        protectedBranches,
		PreserveUnmergedBranches: preserveUnmerged,
		TargetBranch:             repo.Branch,
		GraceWindow:              grace,
		Now:                      s.diskCleanupNowFunc(),
	})
}

func (s *DeskCoordinatorSupervisor) collectWorktreeProtections(
	ctx context.Context, q *dbgen.Queries,
) (protectedPaths, protectedBranches, preserveUnmerged map[string]struct{}, err error) {
	protectedPaths, protectedBranches = s.activeWorktreeProtections()
	pendingPaths, pendingBranches := s.pendingWorktreeProtections()
	for k := range pendingPaths {
		protectedPaths[k] = struct{}{}
	}
	for k := range pendingBranches {
		protectedBranches[k] = struct{}{}
	}
	preserveUnmerged = make(map[string]struct{})
	if q == nil {
		return protectedPaths, protectedBranches, preserveUnmerged, nil
	}
	bindings, err := q.HookListActiveBindings(ctx, dbgen.HookListActiveBindingsParams{})
	if err != nil {
		return protectedPaths, protectedBranches, preserveUnmerged, err
	}
	for _, b := range bindings {
		if key := canonicalWorktreePath(b.Root); key != "" {
			protectedPaths[key] = struct{}{}
		}
		if br := strings.TrimPrefix(strings.TrimSpace(b.Branch), "refs/heads/"); br != "" {
			protectedBranches[br] = struct{}{}
		}
	}
	rows, err := q.CoordinatorListDispatches(ctx, priorPartWorktreeLookupLimit)
	if err != nil {
		return protectedPaths, protectedBranches, preserveUnmerged, err
	}
	for _, row := range rows {
		br := strings.TrimPrefix(strings.TrimSpace(row.Branch), "refs/heads/")
		if isActiveDispatchStatus(row.Status) || (row.Status == coordinator.DispatchStopped && row.InterruptedByRestart) {
			if key := canonicalWorktreePath(row.WorktreePath); key != "" {
				protectedPaths[key] = struct{}{}
			}
			if br != "" {
				protectedBranches[br] = struct{}{}
			}
			continue
		}
		if row.Status == coordinator.DispatchCompleted && br != "" {
			preserveUnmerged[br] = struct{}{}
		}
	}
	return protectedPaths, protectedBranches, preserveUnmerged, nil
}

func (s *DeskCoordinatorSupervisor) pruneOrphanWorktreesForRepo(repoPath string) {
	if s == nil || s.app == nil || s.app.DB == nil || strings.TrimSpace(repoPath) == "" {
		return
	}
	repo, ok := s.resolveRepoByPath(repoPath)
	if !ok {
		repo = gitcheck.Repository{Path: repoPath, Branch: "main"}
	}
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		s.PruneOrphanWorktrees(ctx, q, repo, 0)
	})
}

func (s *DeskCoordinatorSupervisor) recycleFinishedDispatchWorktree(ad *ActiveDispatch, status string) bool {
	if s == nil || ad == nil {
		return false
	}
	s.clearPendingWorktree(ad.worktreePath)
	defer s.TriggerAutoDiskCleanupAsync()
	if status != coordinator.DispatchCompleted || ad.resumed {
		return false
	}
	if strings.TrimSpace(ad.repoPath) == "" || strings.TrimSpace(ad.worktreePath) == "" || strings.TrimSpace(ad.branch) == "" {
		return false
	}
	if s.isWorktreeActive(ad.worktreePath) || !coord.IsCoordinatorWorktreePath(ad.repoPath, ad.worktreePath, ad.branch) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), coord.CleanupGitTimeout)
	defer cancel()
	if !CoordinatorWorktrees().Empty(ctx, ad.repoPath, ad.worktreePath, ad.branch, ad.baseSHA) {
		return false
	}
	if s.worktreePool != nil {
		return s.worktreePool.Release(ctx, ad.repoPath, ad.worktreePath, ad.branch)
	}
	deskruntime.CleanupRunnerWorktreeContext(ctx, ad.repoPath, ad.worktreePath, ad.branch)
	return false
}

func (s *DeskCoordinatorSupervisor) resolveRepoByPath(repoPath string) (gitcheck.Repository, bool) {
	target := canonicalWorktreePath(repoPath)
	if target == "" || s == nil || s.app == nil {
		return gitcheck.Repository{}, false
	}
	if repo, ok := s.app.ActiveRepo(); ok && canonicalWorktreePath(repo.Path) == target {
		return repo, true
	}
	for _, repo := range s.app.Repos {
		if canonicalWorktreePath(repo.Path) == target {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

func (s *DeskCoordinatorSupervisor) activeWorktreeProtections() (map[string]struct{}, map[string]struct{}) {
	paths := make(map[string]struct{})
	branches := make(map[string]struct{})
	if s == nil {
		return paths, branches
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ad := range s.active {
		if ad == nil {
			continue
		}
		if key := canonicalWorktreePath(ad.worktreePath); key != "" {
			paths[key] = struct{}{}
		}
		if br := strings.TrimPrefix(strings.TrimSpace(ad.branch), "refs/heads/"); br != "" {
			branches[br] = struct{}{}
		}
	}
	return paths, branches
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

func scanCoordWorktreeDirs(repoPath string, include func(wtKey string) bool) ([]string, map[string]int64) {
	worktreesRoot := filepath.Join(repoPath, ".worktrees")
	entries, err := os.ReadDir(worktreesRoot)
	if err != nil {
		return nil, nil
	}
	sizes, paths := make(map[string]int64), make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "coord-") {
			continue
		}
		if wtKey := canonicalWorktreePath(filepath.Join(worktreesRoot, entry.Name())); wtKey != "" && (include == nil || include(wtKey)) {
			paths, sizes[wtKey] = append(paths, wtKey), dirSizeBestEffort(wtKey)
		}
	}
	slices.Sort(paths)
	return paths, sizes
}

func filterDryRunOrphanCandidates(
	ctx context.Context, repo gitcheck.Repository, candidates []string,
	protectedBranches, preserveUnmerged map[string]struct{},
) []string {
	if len(candidates) == 0 {
		return nil
	}
	registered := make(map[string]gitcheck.WorktreeEntry)
	if entries, err := repo.ListWorktrees(ctx); err == nil {
		for _, entry := range entries {
			if key := canonicalWorktreePath(entry.Path); key != "" {
				registered[key] = entry
			}
		}
	}
	var out []string
	for _, wtKey := range candidates {
		entry, ok := registered[wtKey]
		if !ok {
			out = append(out, wtKey)
			continue
		}
		br := strings.TrimPrefix(strings.TrimSpace(entry.Branch), "refs/heads/")
		_, protBr := protectedBranches[br]
		_, presBr := preserveUnmerged[br]
		if !entry.Main && !entry.Bare && !entry.Locked && (br == "" || (!protBr && !presBr)) {
			out = append(out, wtKey)
		}
	}
	return out
}

func dirSizeBestEffort(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type()&os.ModeSymlink == 0 && !d.IsDir() {
			if info, iErr := d.Info(); iErr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
