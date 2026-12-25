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

	"vernier/internal/gitcheck"
)

// DefaultWorktreePoolSize bounds the number of idle reusable coordinator worktrees per repository.
const DefaultWorktreePoolSize = 4

// WorktreePool manages a bounded per-repository pool of reusable coordinator worktrees.
// Released worktrees are detached from their old dispatch branch, cleaned while preserving
// web/node_modules, and reused on subsequent Acquire calls via git reset --hard <sha> and
// git clean -fdx -e web/node_modules.
type WorktreePool struct {
	worktrees Worktrees
	maxSize   int

	mu        sync.Mutex
	slots     map[string][]string // canonical repoPath -> idle worktree paths
	releasing map[string]struct{} // canonical wtPath currently being prepared for release
}

// NewWorktreePool constructs a bounded worktree pool. A maxSize <= 0 disables pooling
// so Release immediately removes worktrees via Runtime.Cleanup.
func NewWorktreePool(rt WorktreeRuntime, maxSize int) *WorktreePool {
	if maxSize < 0 {
		maxSize = 0
	}
	return &WorktreePool{
		worktrees: Worktrees{Runtime: rt},
		maxSize:   maxSize,
		slots:     make(map[string][]string),
		releasing: make(map[string]struct{}),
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
	key := canonicalPath(repoPath)
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.slots[key])
}

// Contains reports whether wtPath is currently idle in the pool (or being released into it).
func (p *WorktreePool) Contains(wtPath string) bool {
	if p == nil || strings.TrimSpace(wtPath) == "" {
		return false
	}
	target := canonicalPath(wtPath)
	p.mu.Lock()
	defer p.mu.Unlock()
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
			return p.worktrees.Create(ctx, repo, taskKey, part, profileID, baseRef)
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
	if err := p.runGit(ctx, wtPath, "checkout", "-B", branch, targetSHA); err != nil {
		return "", err
	}
	if err := p.runGit(ctx, wtPath, "reset", "--hard", targetSHA); err != nil {
		return "", err
	}
	if err := p.runGit(ctx, wtPath, "clean", "-fdx", "-e", "web/node_modules"); err != nil {
		return "", err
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
	if err := p.runGit(ctx, wtPath, "reset", "--hard", "HEAD"); err != nil {
		return err
	}
	if err := p.runGit(ctx, wtPath, "checkout", "--detach", "HEAD"); err != nil {
		return err
	}
	if err := p.runGit(ctx, wtPath, "clean", "-fdx", "-e", "web/node_modules"); err != nil {
		return err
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
