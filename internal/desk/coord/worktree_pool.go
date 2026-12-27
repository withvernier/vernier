package coord

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/gitcheck"
)

const (
	// DefaultWorktreePoolSize bounds the number of idle reusable coordinator worktrees per repository.
	DefaultWorktreePoolSize = 4
	// DefaultOrphanWorktreeGrace is the minimum age before an unmerged, untracked
	// .worktrees/coord-* directory may be auto-pruned.
	DefaultOrphanWorktreeGrace = 30 * time.Minute
)

// OrphanPruneOptions controls safe pruning of orphaned .worktrees/coord-* directories.
type OrphanPruneOptions struct {
	ProtectedPaths           map[string]struct{}
	ProtectedBranches        map[string]struct{}
	PreserveUnmergedBranches map[string]struct{}
	TargetBranch             string
	GraceWindow              time.Duration
	Now                      func() time.Time
}

// PruneOrphansResult reports the orphaned .worktrees/coord-* paths removed.
type PruneOrphansResult struct {
	Removed []string
	Pruned  bool
}

type acquiredWorktree struct {
	baseSHA string
	at      time.Time
}

// WorktreePool manages a bounded per-repository pool of reusable coordinator worktrees.
type WorktreePool struct {
	worktrees Worktrees
	maxSize   int

	mu        sync.Mutex
	slots     map[string][]string         // canonical repoPath -> idle worktree paths
	releasing map[string]struct{}         // canonical wtPath currently being prepared for release or prune
	acquired  map[string]acquiredWorktree // canonical wtPath -> initial baseSHA & acquire timestamp
	creating  int                         // number of concurrent git worktree add calls in flight
}

// NewWorktreePool constructs a bounded worktree pool (maxSize <= 0 disables pooling).
func NewWorktreePool(rt WorktreeRuntime, maxSize int) *WorktreePool {
	return &WorktreePool{
		worktrees: Worktrees{Runtime: rt}, maxSize: max(maxSize, 0),
		slots: make(map[string][]string), releasing: make(map[string]struct{}),
		acquired: make(map[string]acquiredWorktree),
	}
}

// MaxSize returns the configured per-repository idle slot cap.
func (p *WorktreePool) MaxSize() int {
	if p == nil {
		return 0
	}
	return p.maxSize
}

// Len returns the number of currently idle pooled worktrees for repoPath.
func (p *WorktreePool) Len(repoPath string) int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.slots[canonicalPath(repoPath)])
}

// Contains reports whether wtPath is currently idle in the pool (or being released into it).
func (p *WorktreePool) Contains(wtPath string) bool {
	if p == nil || strings.TrimSpace(wtPath) == "" {
		return false
	}
	target := canonicalPath(wtPath)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.containsLocked(target)
}

func (p *WorktreePool) containsLocked(target string) bool {
	if _, ok := p.releasing[target]; ok {
		return true
	}
	for _, list := range p.slots {
		if slices.Contains(list, target) {
			return true
		}
	}
	return false
}

// Acquire returns a coordinator worktree checked out on a fresh coord/* branch at baseRef.
// It reuses an idle slot from the pool when available (resetting to target SHA and running
// git clean -fdx -e web/node_modules), or falls back to creating a new worktree.
func (p *WorktreePool) Acquire(ctx context.Context, repo gitcheck.Repository, taskKey, part, profileID, baseRef string) (wtPath, branch, baseSHA string, err error) {
	if p == nil || p.worktrees.Runtime == nil {
		return "", "", "", errors.New("worktree pool runtime is not configured")
	}
	repoKey := canonicalPath(repo.Path)
	slug := coordinatorWorktreeSlug(taskKey, part, profileID, p.worktrees.Runtime.ShortSuffix())
	branch = "coord/" + slug

	for {
		slot, ok := p.popSlot(repoKey)
		if !ok {
			p.mu.Lock()
			p.creating++
			p.mu.Unlock()
			wtPath, branch, baseSHA, err = p.worktrees.Create(ctx, repo, taskKey, part, profileID, baseRef)
			p.mu.Lock()
			p.creating--
			if err == nil && wtPath != "" {
				p.acquired[canonicalPath(wtPath)] = acquiredWorktree{baseSHA: baseSHA, at: time.Now()}
			}
			p.mu.Unlock()
			return wtPath, branch, baseSHA, err
		}
		info, statErr := os.Stat(slot)
		if statErr != nil || !info.IsDir() {
			continue
		}
		targetSHA, revErr := p.worktrees.GitOutput(ctx, repo.Path, "rev-parse", "--verify", baseRef+"^{commit}")
		if revErr != nil {
			p.pushSlotIfRoom(repoKey, slot)
			return "", "", "", fmt.Errorf("не удалось разрешить базу %q для worktree: %w", baseRef, revErr)
		}
		headSHA, prepErr := p.prepareSlotForDispatch(ctx, repo, slot, branch, targetSHA)
		if prepErr != nil {
			p.worktrees.Runtime.Cleanup(repo.Path, slot, branch)
			continue
		}
		p.mu.Lock()
		p.acquired[canonicalPath(slot)] = acquiredWorktree{baseSHA: headSHA, at: time.Now()}
		p.mu.Unlock()
		return slot, branch, headSHA, nil
	}
}

// Release returns a finished/stopped/replaced coordinator worktree to the pool, or removes it
// when the pool is disabled, full, or the worktree cannot be cleanly detached and reset.
// It returns true if the worktree was retained in the pool and false if it was removed or ignored.
func (p *WorktreePool) Release(ctx context.Context, repoPath, wtPath, branch string) bool {
	if p == nil || p.worktrees.Runtime == nil {
		return false
	}
	if !isCoordinatorWorktreePath(repoPath, wtPath, branch) {
		return false
	}
	repoKey := canonicalPath(repoPath)
	wtKey := canonicalPath(wtPath)

	info, err := os.Stat(wtKey)
	if err != nil || !info.IsDir() {
		p.deleteBranchBestEffort(ctx, repoPath, branch)
		return false
	}

	// Guard against touching a worktree that has already been reassigned to another branch.
	if curBranch, bErr := p.worktrees.GitOutput(ctx, wtKey, "symbolic-ref", "--short", "HEAD"); bErr == nil && curBranch != "" && curBranch != branch {
		return false
	}

	p.mu.Lock()
	delete(p.acquired, wtKey)
	if slices.Contains(p.slots[repoKey], wtKey) {
		p.mu.Unlock()
		return true
	}
	if _, busy := p.releasing[wtKey]; busy {
		p.mu.Unlock()
		return true
	}
	if p.maxSize <= 0 || len(p.slots[repoKey]) >= p.maxSize {
		p.mu.Unlock()
		p.worktrees.Runtime.Cleanup(repoPath, wtKey, branch)
		return false
	}
	p.releasing[wtKey] = struct{}{}
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		delete(p.releasing, wtKey)
		p.mu.Unlock()
	}()

	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), CleanupGitTimeout)
	defer cancel()

	if err := p.resetAndDetachSlot(cleanCtx, repoPath, wtKey, branch); err != nil {
		p.worktrees.Runtime.Cleanup(repoPath, wtKey, branch)
		return false
	}

	p.mu.Lock()
	if !slices.Contains(p.slots[repoKey], wtKey) && len(p.slots[repoKey]) < p.maxSize {
		p.slots[repoKey] = append(p.slots[repoKey], wtKey)
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()

	p.worktrees.Runtime.Cleanup(repoPath, wtKey, branch)
	return false
}

// Drain removes all currently idle pooled worktrees for repoPath (or all repos if repoPath is empty).
func (p *WorktreePool) Drain(repoPath string) {
	if p == nil || p.worktrees.Runtime == nil {
		return
	}
	type item struct{ repo, wt string }
	var toRemove []item
	p.mu.Lock()
	if strings.TrimSpace(repoPath) == "" {
		for r, list := range p.slots {
			for _, wt := range list {
				toRemove = append(toRemove, item{repo: r, wt: wt})
			}
		}
		clear(p.slots)
	} else {
		key := canonicalPath(repoPath)
		for _, wt := range p.slots[key] {
			toRemove = append(toRemove, item{repo: key, wt: wt})
		}
		delete(p.slots, key)
	}
	p.mu.Unlock()

	for _, it := range toRemove {
		p.worktrees.Runtime.Cleanup(it.repo, it.wt, "")
	}
}

type orphanPruneState struct {
	repoPath, targetBranch              string
	registered                          map[string]gitcheck.WorktreeEntry
	protectedBranches, preserveUnmerged map[string]struct{}
	grace                               time.Duration
	now                                 time.Time
}

// PruneOrphans safely removes orphaned .worktrees/coord-* directories in repoPath.
func (p *WorktreePool) PruneOrphans(ctx context.Context, repoPath string, opts OrphanPruneOptions) PruneOrphansResult {
	var res PruneOrphansResult
	if p == nil || p.worktrees.Runtime == nil || strings.TrimSpace(repoPath) == "" || ctx.Err() != nil {
		return res
	}
	protectedPaths := normalizeStringSet(opts.ProtectedPaths, canonicalPath)
	candidates := p.collectOrphanCandidates(repoPath, protectedPaths)
	if len(candidates) == 0 {
		return res
	}
	pruneCtx, cancel := context.WithTimeout(ctx, CleanupGitTimeout)
	defer cancel()
	registered, hasPrunableCoord, err := p.loadRegisteredWorktrees(pruneCtx, repoPath, protectedPaths)
	if err != nil {
		return res
	}
	st := newOrphanPruneState(repoPath, registered, opts)
	for _, wtKey := range candidates {
		if !p.claimForPrune(wtKey) {
			continue
		}
		removed := p.pruneOrphanCandidate(pruneCtx, wtKey, st)
		p.mu.Lock()
		delete(p.releasing, wtKey)
		p.mu.Unlock()
		if removed {
			res.Removed = append(res.Removed, wtKey)
		}
	}
	if len(res.Removed) > 0 || hasPrunableCoord {
		if p.runGit(pruneCtx, repoPath, "worktree", "prune") == nil {
			res.Pruned = true
		}
	}
	return res
}

func newOrphanPruneState(repoPath string, registered map[string]gitcheck.WorktreeEntry, opts OrphanPruneOptions) orphanPruneState {
	target, grace, now := strings.TrimSpace(opts.TargetBranch), opts.GraceWindow, time.Now()
	if target == "" {
		target = "main"
	}
	if grace <= 0 {
		grace = DefaultOrphanWorktreeGrace
	}
	if opts.Now != nil {
		now = opts.Now()
	}
	return orphanPruneState{
		repoPath: repoPath, targetBranch: target, registered: registered, grace: grace, now: now,
		protectedBranches: normalizeStringSet(opts.ProtectedBranches, normalizeBranchName),
		preserveUnmerged:  normalizeStringSet(opts.PreserveUnmergedBranches, normalizeBranchName),
	}
}

func (p *WorktreePool) collectOrphanCandidates(repoPath string, protectedPaths map[string]struct{}) []string {
	worktreesRoot := filepath.Join(repoPath, ".worktrees")
	dirEntries, err := os.ReadDir(worktreesRoot)
	if err != nil {
		return nil
	}
	var candidates []string
	for _, entry := range dirEntries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "coord-") {
			continue
		}
		wtKey := canonicalPath(filepath.Join(worktreesRoot, entry.Name()))
		if !isCoordinatorWorktreeDir(repoPath, wtKey) || p.Contains(wtKey) {
			continue
		}
		if _, protected := protectedPaths[wtKey]; !protected {
			candidates = append(candidates, wtKey)
		}
	}
	return candidates
}

func (p *WorktreePool) pruneOrphanCandidate(ctx context.Context, wtKey string, st orphanPruneState) bool {
	entry, isRegistered := st.registered[wtKey]
	if !isRegistered {
		p.mu.Lock()
		creating := p.creating > 0
		p.mu.Unlock()
		return !creating && p.removeOrphanWorktree(ctx, st.repoPath, wtKey, "", false)
	}
	if _, protected := st.protectedBranches[entry.Branch]; entry.Branch != "" && protected {
		return false
	}
	shouldRemove, branchToDelete := p.shouldRemoveRegisteredOrphan(ctx, wtKey, entry, st)
	return shouldRemove && p.removeOrphanWorktree(ctx, st.repoPath, wtKey, branchToDelete, true)
}

func (p *WorktreePool) loadRegisteredWorktrees(ctx context.Context, repoPath string, protectedPaths map[string]struct{}) (map[string]gitcheck.WorktreeEntry, bool, error) {
	entries, err := (gitcheck.Repository{Path: repoPath}).ListWorktrees(ctx)
	if err != nil {
		return nil, false, err
	}
	byPath := make(map[string]gitcheck.WorktreeEntry, len(entries))
	hasPrunableCoord := false
	for _, entry := range entries {
		key := canonicalPath(entry.Path)
		if key == "" {
			continue
		}
		byPath[key] = entry
		if _, protected := protectedPaths[key]; entry.Prunable && isCoordinatorWorktreeDir(repoPath, key) && !protected && !p.Contains(key) {
			hasPrunableCoord = true
		}
	}
	return byPath, hasPrunableCoord, nil
}

func (p *WorktreePool) shouldRemoveRegisteredOrphan(ctx context.Context, wtKey string, entry gitcheck.WorktreeEntry, st orphanPruneState) (bool, string) {
	if entry.Main || entry.Bare || entry.Locked || (entry.Branch != "" && !strings.HasPrefix(entry.Branch, "coord/")) {
		return false, ""
	}
	if entry.Prunable {
		if entry.Branch != "" && p.isBranchMerged(ctx, st.repoPath, entry.Branch, st.targetBranch) {
			return true, entry.Branch
		}
		return true, ""
	}
	if entry.Detached || entry.Branch == "" {
		return p.isWorktreeClean(ctx, wtKey) || st.now.Sub(worktreeDirLastActivity(wtKey)) >= st.grace, ""
	}
	if p.isFreshlyAcquired(wtKey, entry.Head, st.now, st.grace) {
		return false, ""
	}
	if p.isBranchMerged(ctx, st.repoPath, entry.Branch, st.targetBranch) && p.isWorktreeClean(ctx, wtKey) {
		return true, entry.Branch
	}
	if _, preserve := st.preserveUnmerged[entry.Branch]; preserve {
		return false, ""
	}
	if st.now.Sub(worktreeDirLastActivity(wtKey)) >= st.grace {
		return true, entry.Branch
	}
	return false, ""
}

func (p *WorktreePool) removeOrphanWorktree(ctx context.Context, repoPath, wtKey, branch string, registered bool) bool {
	if !isCoordinatorWorktreeDir(repoPath, wtKey) {
		return false
	}
	if registered {
		p.worktrees.Runtime.Cleanup(repoPath, wtKey, branch)
		if _, err := os.Stat(wtKey); os.IsNotExist(err) {
			return true
		}
	}
	if err := os.RemoveAll(wtKey); err != nil {
		return false
	}
	if branch != "" {
		p.deleteBranchBestEffort(ctx, repoPath, branch)
	}
	return true
}

func (p *WorktreePool) isWorktreeClean(ctx context.Context, wtPath string) bool {
	out, err := p.worktrees.GitOutput(ctx, wtPath, "status", "--porcelain", "--untracked-files=normal")
	return err == nil && out == ""
}

func (p *WorktreePool) isBranchMerged(ctx context.Context, repoPath, branch, targetBranch string) bool {
	return strings.TrimSpace(branch) != "" && strings.TrimSpace(targetBranch) != "" &&
		p.runGit(ctx, repoPath, "merge-base", "--is-ancestor", "refs/heads/"+branch, "refs/heads/"+targetBranch) == nil
}

func (p *WorktreePool) isFreshlyAcquired(wtKey, headSHA string, now time.Time, grace time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	slot, ok := p.acquired[wtKey]
	if !ok {
		return false
	}
	if now.Sub(slot.at) >= grace {
		delete(p.acquired, wtKey)
		return false
	}
	return headSHA == "" || headSHA == slot.baseSHA
}

func (p *WorktreePool) claimForPrune(wtKey string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.containsLocked(wtKey) {
		return false
	}
	p.releasing[wtKey] = struct{}{}
	return true
}

func isCoordinatorWorktreeDir(repoPath, wtPath string) bool {
	if strings.TrimSpace(repoPath) == "" || strings.TrimSpace(wtPath) == "" || !strings.HasPrefix(filepath.Base(wtPath), "coord-") {
		return false
	}
	worktreesRoot, resolvedWT := canonicalPath(filepath.Join(repoPath, ".worktrees")), canonicalPath(wtPath)
	if worktreesRoot == "" || resolvedWT == "" {
		return false
	}
	rel, err := filepath.Rel(worktreesRoot, resolvedWT)
	return err == nil && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		!strings.ContainsRune(rel, filepath.Separator) &&
		strings.HasPrefix(rel, "coord-")
}

func worktreeDirLastActivity(wtPath string) time.Time {
	var latest time.Time
	consider := func(path string) {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	consider(wtPath)
	gitFile := filepath.Join(wtPath, ".git")
	info, err := os.Stat(gitFile)
	if err != nil {
		return latest
	}
	if info.ModTime().After(latest) {
		latest = info.ModTime()
	}
	if info.IsDir() {
		return latest
	}
	raw, err := os.ReadFile(gitFile)
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if err != nil || !ok {
		return latest
	}
	if gitDir = strings.TrimSpace(gitDir); !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(wtPath, gitDir)
	}
	consider(filepath.Join(gitDir, "HEAD"))
	consider(filepath.Join(gitDir, "index"))
	return latest
}

func normalizeBranchName(br string) string { return strings.TrimPrefix(strings.TrimSpace(br), "refs/heads/") }

func normalizeStringSet(in map[string]struct{}, norm func(string) string) map[string]struct{} {
	out := make(map[string]struct{}, len(in))
	for k := range in {
		if v := norm(k); v != "" {
			out[v] = struct{}{}
		}
	}
	return out
}

func (p *WorktreePool) popSlot(repoKey string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.slots[repoKey]
	if len(list) == 0 {
		return "", false
	}
	last := len(list) - 1
	wt := list[last]
	if last == 0 {
		delete(p.slots, repoKey)
	} else {
		p.slots[repoKey] = list[:last]
	}
	return wt, true
}

func (p *WorktreePool) pushSlotIfRoom(repoKey, wtKey string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.maxSize <= 0 || len(p.slots[repoKey]) >= p.maxSize || slices.Contains(p.slots[repoKey], wtKey) {
		return
	}
	p.slots[repoKey] = append(p.slots[repoKey], wtKey)
}

func (p *WorktreePool) prepareSlotForDispatch(ctx context.Context, repo gitcheck.Repository, wtPath, branch, targetSHA string) (string, error) {
	for _, args := range [][]string{{"checkout", "-B", branch, targetSHA}, {"reset", "--hard", targetSHA}, {"clean", "-fdx", "-e", "web/node_modules"}} {
		if err := p.runGit(ctx, wtPath, args...); err != nil {
			return "", err
		}
	}
	headSHA, err := repo.WorktreeHead(ctx, wtPath, branch)
	if err != nil {
		return "", err
	}
	if headSHA != targetSHA {
		return "", fmt.Errorf("worktree HEAD %s != expected %s", headSHA, targetSHA)
	}
	return headSHA, nil
}

func (p *WorktreePool) resetAndDetachSlot(ctx context.Context, repoPath, wtPath, branch string) error {
	for _, args := range [][]string{{"reset", "--hard", "HEAD"}, {"checkout", "--detach", "HEAD"}, {"clean", "-fdx", "-e", "web/node_modules"}} {
		if err := p.runGit(ctx, wtPath, args...); err != nil {
			return err
		}
	}
	p.deleteBranchBestEffort(ctx, repoPath, branch)
	return nil
}

func (p *WorktreePool) deleteBranchBestEffort(ctx context.Context, repoPath, branch string) {
	if strings.TrimSpace(branch) == "" {
		return
	}
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), CleanupGitTimeout)
	defer cancel()
	_ = p.runGit(cleanCtx, repoPath, "branch", "-D", branch)
}

func (p *WorktreePool) runGit(ctx context.Context, dir string, args ...string) error {
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = p.worktrees.Runtime.GitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func canonicalPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(trimmed)
}
