package eval

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultEvalSlotCount         = 4
	defaultOrphanEvalWorktreeAge = 15 * time.Minute
	slotPollInterval             = 25 * time.Millisecond
)

var (
	errSlotSymlink  = errors.New("eval: symlink detected in slot path")
	defaultEvalPool = newSlotPool("")
)

type slotPool struct {
	baseDir     string
	slotCount   int
	pruneMinAge time.Duration

	mu          sync.Mutex
	inUse       map[string]bool
	notify      chan struct{}
	prunedRepos sync.Map
}

type acquiredSlot struct {
	Dir         string
	pool        *slotPool
	lockFile    *os.File
	commitSHA   string
	releaseOnce sync.Once
}

func newSlotPool(baseDir string) *slotPool {
	return &slotPool{
		baseDir:     strings.TrimSpace(baseDir),
		slotCount:   defaultEvalSlotCount,
		pruneMinAge: defaultOrphanEvalWorktreeAge,
		inUse:       make(map[string]bool),
		notify:      make(chan struct{}),
	}
}

func (p *slotPool) Acquire(ctx context.Context, repoRoot, commitSHA, treeSHA string) (*acquiredSlot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	commonGitDir, err := resolveRepoCommonGitDir(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	objectsDir := filepath.Join(commonGitDir, "objects")

	p.maybeCleanupOrphanedWorktrees(repoRoot, commonGitDir)

	slotsRoot, err := p.resolveEvalSlotsRoot()
	if err != nil {
		return nil, err
	}
	repoSlotDir := filepath.Join(slotsRoot, repoSlotHash(commonGitDir))
	if err := ensureRealDir(repoSlotDir, 0o700); err != nil {
		return nil, fmt.Errorf("eval: prepare repo slot dir: %w", err)
	}

	slotDir, lockFile, err := p.acquireSlotLock(ctx, repoSlotDir)
	if err != nil {
		return nil, err
	}
	if err := prepareSlot(ctx, slotDir, objectsDir, commitSHA, treeSHA); err != nil {
		p.releaseSlotLock(slotDir, lockFile)
		return nil, err
	}
	return &acquiredSlot{
		Dir:       slotDir,
		pool:      p,
		lockFile:  lockFile,
		commitSHA: commitSHA,
	}, nil
}

func (s *acquiredSlot) Release(dirtyAfterEval bool) {
	if s == nil {
		return
	}
	s.releaseOnce.Do(func() {
		defer s.pool.releaseSlotLock(s.Dir, s.lockFile)

		if err := verifySlotTreeNoSymlinks(s.Dir); err != nil {
			return
		}

		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		if dirtyAfterEval {
			gotCommit, err := gitOutput(cleanupCtx, s.Dir, "rev-parse", "--verify", "HEAD^{commit}")
			if err != nil || gotCommit != s.commitSHA {
				_ = os.RemoveAll(s.Dir)
				return
			}
		}

		if _, err := gitCombined(cleanupCtx, s.Dir, "reset", "--hard"); err != nil {
			_ = os.RemoveAll(s.Dir)
			return
		}
		if _, err := gitCombined(cleanupCtx, s.Dir, "clean", "-ffdx"); err != nil {
			_ = os.RemoveAll(s.Dir)
			return
		}
	})
}

func (p *slotPool) resolveEvalSlotsRoot() (string, error) {
	if p.baseDir == "" {
		return resolveDefaultEvalSlotsRoot()
	}

	cleanBase := filepath.Clean(p.baseDir)
	if err := verifyNotSymlinkIfExists(cleanBase, true); err != nil {
		return "", err
	}
	parent := filepath.Dir(cleanBase)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("eval: create slot parent dir: %w", err)
	}
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		cleanBase = filepath.Join(resolvedParent, filepath.Base(cleanBase))
	}
	if err := ensureRealDir(cleanBase, 0o700); err != nil {
		return "", err
	}
	return cleanBase, nil
}

func resolveDefaultEvalSlotsRoot() (string, error) {
	cacheDir, err := os.UserCacheDir()
	usingFallback := err != nil || strings.TrimSpace(cacheDir) == ""
	if usingFallback {
		tmpBase := filepath.Clean(os.TempDir())
		if resolved, evalErr := filepath.EvalSymlinks(tmpBase); evalErr == nil {
			tmpBase = resolved
		}
		cacheDir = filepath.Join(tmpBase, fmt.Sprintf("vernier-cache-%d", os.Getuid()))
		if err := ensureRealDir(cacheDir, 0o700); err != nil {
			return "", fmt.Errorf("eval: create fallback cache dir: %w", err)
		}
	} else {
		cacheDir = filepath.Clean(cacheDir)
		if err := os.MkdirAll(cacheDir, 0o700); err != nil {
			return "", fmt.Errorf("eval: create cache dir: %w", err)
		}
		if resolved, evalErr := filepath.EvalSymlinks(cacheDir); evalErr == nil {
			cacheDir = resolved
		}
	}

	vernierDir := filepath.Join(cacheDir, "vernier")
	if err := ensureRealDir(vernierDir, 0o700); err != nil {
		return "", err
	}
	slotsRoot := filepath.Join(vernierDir, "eval-slots")
	if err := ensureRealDir(slotsRoot, 0o700); err != nil {
		return "", err
	}
	return slotsRoot, nil
}

func (p *slotPool) acquireSlotLock(ctx context.Context, repoSlotDir string) (string, *os.File, error) {
	count := p.slotCount
	if count <= 0 {
		count = defaultEvalSlotCount
	}

	for {
		if err := ctx.Err(); err != nil {
			return "", nil, fmt.Errorf("eval: acquire slot cancelled: %w", err)
		}

		p.mu.Lock()
		waitCh := p.notify
		p.mu.Unlock()

		for i := 0; i < count; i++ {
			slotDir := filepath.Join(repoSlotDir, fmt.Sprintf("slot-%d", i))
			lockPath := filepath.Join(repoSlotDir, fmt.Sprintf("slot-%d.lock", i))

			if !p.tryClaimInProcess(slotDir) {
				continue
			}

			lockFile, busy, err := tryFlockSlot(lockPath)
			if err != nil {
				p.unclaimInProcess(slotDir, true)
				return "", nil, err
			}
			if busy {
				// Another OS process holds this slot's flock; release our in-process claim
				// WITHOUT closing p.notify so waiting goroutines sleep until slotPollInterval
				// or a real in-process release instead of busy-spinning at 100% CPU.
				p.unclaimInProcess(slotDir, false)
				continue
			}
			return slotDir, lockFile, nil
		}

		timer := time.NewTimer(slotPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", nil, fmt.Errorf("eval: acquire slot cancelled: %w", ctx.Err())
		case <-waitCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (p *slotPool) tryClaimInProcess(slotDir string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inUse[slotDir] {
		return false
	}
	p.inUse[slotDir] = true
	return true
}

func (p *slotPool) unclaimInProcess(slotDir string, notify bool) {
	p.mu.Lock()
	delete(p.inUse, slotDir)
	if notify {
		close(p.notify)
		p.notify = make(chan struct{})
	}
	p.mu.Unlock()
}

func (p *slotPool) releaseSlotLock(slotDir string, lockFile *os.File) {
	if lockFile != nil {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
	}
	p.unclaimInProcess(slotDir, true)
}

func tryFlockSlot(lockPath string) (*os.File, bool, error) {
	if err := verifyNotSymlinkIfExists(lockPath, false); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, false, fmt.Errorf("%w: %s", errSlotSymlink, lockPath)
		}
		return nil, false, fmt.Errorf("eval: open slot lock %q: %w", lockPath, err)
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		if statErr != nil {
			return nil, false, fmt.Errorf("eval: stat slot lock %q: %w", lockPath, statErr)
		}
		return nil, false, fmt.Errorf("eval: slot lock %q is not a regular file", lockPath)
	}

	if flockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); flockErr != nil {
		_ = f.Close()
		if errors.Is(flockErr, syscall.EWOULDBLOCK) || errors.Is(flockErr, syscall.EAGAIN) {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("eval: flock slot lock %q: %w", lockPath, flockErr)
	}
	return f, false, nil
}

func prepareSlot(ctx context.Context, slotDir, objectsDir, commitSHA, treeSHA string) error {
	if err := verifySlotTreeNoSymlinks(slotDir); err != nil {
		return err
	}

	err := syncAndVerifySlot(ctx, slotDir, objectsDir, commitSHA, treeSHA)
	if err == nil {
		return nil
	}
	if errors.Is(err, errSlotSymlink) || ctx.Err() != nil {
		return err
	}

	// Fail-closed recovery for corrupted/dirty slot: never recreate over a symlink.
	if symErr := verifyNotSymlinkIfExists(slotDir, false); symErr != nil {
		return symErr
	}
	if rmErr := os.RemoveAll(slotDir); rmErr != nil {
		return fmt.Errorf("eval: remove corrupted slot %q: %w (cause: %v)", slotDir, rmErr, err)
	}
	if retryErr := syncAndVerifySlot(ctx, slotDir, objectsDir, commitSHA, treeSHA); retryErr != nil {
		return fmt.Errorf("eval: prepare recreated slot: %w", retryErr)
	}
	return nil
}

func syncAndVerifySlot(ctx context.Context, slotDir, objectsDir, commitSHA, treeSHA string) error {
	if err := ensureRealDir(slotDir, 0o700); err != nil {
		return err
	}
	if err := verifySlotTreeNoSymlinks(slotDir); err != nil {
		return err
	}

	gitDir := filepath.Join(slotDir, ".git")
	info, err := os.Lstat(gitDir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if out, initErr := gitCombined(ctx, slotDir, "init", "-q", "--template="); initErr != nil {
			return fmt.Errorf("eval: git init slot: %w (%s)", initErr, strings.TrimSpace(string(out)))
		}
	case err != nil:
		return fmt.Errorf("eval: stat slot .git: %w", err)
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%w: %s", errSlotSymlink, gitDir)
	case !info.IsDir():
		return fmt.Errorf("eval: corrupted .git entry in slot %q", slotDir)
	}

	if err := ensureSlotAlternates(gitDir, objectsDir); err != nil {
		return err
	}
	if out, err := gitCombined(ctx, slotDir, "checkout", "--detach", "--force", commitSHA); err != nil {
		return fmt.Errorf("eval: checkout %s in slot: %w (%s)", commitSHA, err, strings.TrimSpace(string(out)))
	}
	if out, err := gitCombined(ctx, slotDir, "clean", "-ffdx"); err != nil {
		return fmt.Errorf("eval: clean slot: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return verifySlotCleanAtCommit(ctx, slotDir, commitSHA, treeSHA)
}

func ensureSlotAlternates(gitDir, objectsDir string) error {
	objectsRoot := filepath.Join(gitDir, "objects")
	if err := ensureRealDir(objectsRoot, 0o700); err != nil {
		return err
	}
	infoDir := filepath.Join(objectsRoot, "info")
	if err := ensureRealDir(infoDir, 0o700); err != nil {
		return err
	}
	altPath := filepath.Join(infoDir, "alternates")
	if err := verifyNotSymlinkIfExists(altPath, false); err != nil {
		return err
	}

	want := objectsDir + "\n"
	if existing, err := os.ReadFile(altPath); err == nil && string(existing) == want {
		return nil
	}
	if err := os.WriteFile(altPath, []byte(want), 0o600); err != nil {
		return fmt.Errorf("eval: write slot alternates: %w", err)
	}
	return nil
}

func verifySlotCleanAtCommit(ctx context.Context, slotDir, expectedCommitSHA, expectedTreeSHA string) error {
	gotCommit, err := gitOutput(ctx, slotDir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return fmt.Errorf("eval: verify slot HEAD commit: %w", err)
	}
	if gotCommit != expectedCommitSHA {
		return fmt.Errorf("eval: slot HEAD commit mismatch: got %s want %s", gotCommit, expectedCommitSHA)
	}

	gotTree, err := gitOutput(ctx, slotDir, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return fmt.Errorf("eval: verify slot HEAD tree: %w", err)
	}
	if gotTree != expectedTreeSHA {
		return fmt.Errorf("eval: slot HEAD tree mismatch: got %s want %s", gotTree, expectedTreeSHA)
	}

	statusRaw, err := gitRaw(ctx, slotDir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return fmt.Errorf("eval: verify slot status: %w", err)
	}
	if len(bytes.TrimSpace(statusRaw)) != 0 {
		return fmt.Errorf("eval: slot is dirty after prepare: %s", strings.TrimSpace(string(statusRaw)))
	}
	return nil
}

func verifySlotTreeNoSymlinks(slotDir string) error {
	if err := verifyNotSymlinkIfExists(slotDir, true); err != nil {
		return err
	}
	gitDir := filepath.Join(slotDir, ".git")
	if err := verifyNotSymlinkIfExists(gitDir, false); err != nil {
		return err
	}
	info, err := os.Lstat(gitDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	objectsDir := filepath.Join(gitDir, "objects")
	if err := verifyNotSymlinkIfExists(objectsDir, true); err != nil {
		return err
	}
	infoDir := filepath.Join(objectsDir, "info")
	if err := verifyNotSymlinkIfExists(infoDir, true); err != nil {
		return err
	}
	altPath := filepath.Join(infoDir, "alternates")
	return verifyNotSymlinkIfExists(altPath, false)
}

func ensureRealDir(dir string, perm os.FileMode) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := os.Mkdir(dir, perm); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return mkErr
		}
		info, err = os.Lstat(dir)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", errSlotSymlink, dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("eval: path %q is not a directory", dir)
	}
	return nil
}

func verifyNotSymlinkIfExists(path string, mustBeDir bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", errSlotSymlink, path)
	}
	if mustBeDir && !info.IsDir() {
		return fmt.Errorf("eval: path %q is not a directory", path)
	}
	return nil
}

func resolveRepoCommonGitDir(ctx context.Context, repoRoot string) (string, error) {
	commonDir, err := gitOutput(ctx, repoRoot, "rev-parse", "--git-common-dir")
	if err != nil || strings.TrimSpace(commonDir) == "" {
		return "", fmt.Errorf("eval: resolve git common dir: %w", err)
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(repoRoot, commonDir)
	}
	commonDir = filepath.Clean(commonDir)
	if resolved, evalErr := filepath.EvalSymlinks(commonDir); evalErr == nil {
		commonDir = resolved
	}
	if strings.ContainsAny(commonDir, "\r\n\x00") {
		return "", fmt.Errorf("eval: invalid git common dir %q", commonDir)
	}
	objectsDir := filepath.Join(commonDir, "objects")
	info, statErr := os.Stat(objectsDir)
	if statErr != nil || !info.IsDir() {
		return "", fmt.Errorf("eval: repository objects dir not found in %q", objectsDir)
	}
	return commonDir, nil
}

func repoSlotHash(commonGitDir string) string {
	sum := sha256.Sum256([]byte(commonGitDir))
	return fmt.Sprintf("%x", sum)
}

func (p *slotPool) maybeCleanupOrphanedWorktrees(repoRoot, commonGitDir string) {
	if _, loaded := p.prunedRepos.LoadOrStore(commonGitDir, struct{}{}); loaded {
		return
	}
	minAge := p.pruneMinAge
	if minAge <= 0 {
		minAge = defaultOrphanEvalWorktreeAge
	}
	cleanupOrphanedEvalWorktrees(repoRoot, commonGitDir, minAge)
}

func cleanupOrphanedEvalWorktrees(repoRoot, commonGitDir string, minAge time.Duration) {
	worktreesDir := filepath.Join(commonGitDir, "worktrees")
	wtInfo, err := os.Lstat(worktreesDir)
	if err != nil || !wtInfo.IsDir() || wtInfo.Mode()&os.ModeSymlink != 0 {
		return
	}
	entries, err := os.ReadDir(worktreesDir)
	if err != nil {
		return
	}

	tmpRoot := filepath.Clean(os.TempDir())
	if resolved, evalErr := filepath.EvalSymlinks(tmpRoot); evalErr == nil {
		tmpRoot = resolved
	}
	now := time.Now()

	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "ctx-eval-") {
			continue
		}
		entryDir := filepath.Join(worktreesDir, name)
		entryInfo, lstatErr := os.Lstat(entryDir)
		if lstatErr != nil || !entryInfo.IsDir() || entryInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if _, lockErr := os.Lstat(filepath.Join(entryDir, "locked")); !errors.Is(lockErr, os.ErrNotExist) {
			continue
		}

		newestMod := entryInfo.ModTime()
		gitdirPath := filepath.Join(entryDir, "gitdir")
		if gdInfo, gdErr := os.Lstat(gitdirPath); gdErr == nil && gdInfo.ModTime().After(newestMod) {
			newestMod = gdInfo.ModTime()
		}
		if now.Sub(newestMod) < minAge {
			continue
		}

		if rawGitDir, readErr := os.ReadFile(gitdirPath); readErr == nil {
			wtGitFile := strings.TrimSpace(string(rawGitDir))
			if wtGitFile != "" && filepath.IsAbs(wtGitFile) {
				wtDir := filepath.Clean(filepath.Dir(wtGitFile))
				if isSafeTempEvalWorktreeDir(wtDir, tmpRoot, repoRoot, commonGitDir) {
					_ = os.RemoveAll(wtDir)
				}
			}
		}
		_ = os.RemoveAll(entryDir)
	}
}

func isSafeTempEvalWorktreeDir(wtDir, tmpRoot, repoRoot, commonGitDir string) bool {
	if wtDir == "" || wtDir == repoRoot || wtDir == commonGitDir {
		return false
	}
	if !strings.HasPrefix(filepath.Base(wtDir), "ctx-eval-") {
		return false
	}
	info, err := os.Lstat(wtDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	candidate := wtDir
	if resolvedParent, evalErr := filepath.EvalSymlinks(filepath.Dir(wtDir)); evalErr == nil {
		candidate = filepath.Join(resolvedParent, filepath.Base(wtDir))
	}
	rel, err := filepath.Rel(tmpRoot, candidate)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
