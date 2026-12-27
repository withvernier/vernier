package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestSlotPoolRecoversCorruptedAndDirtySlot(t *testing.T) {
	t.Parallel()
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	pool := newSlotPool(filepath.Join(t.TempDir(), "eval-slots"))

	// Prime slot-0 cleanly.
	slot, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA)
	if err != nil {
		t.Fatalf("initial Acquire failed: %v", err)
	}
	slotDir := slot.Dir
	slot.Release(false)

	// Corrupt slot-0: replace .git with a regular file and drop dirty files.
	if err := os.RemoveAll(filepath.Join(slotDir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slotDir, ".git"), []byte("broken-git-entry\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slotDir, "dirty-leftover.txt"), []byte("stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slotDir, "hello.txt"), []byte("corrupted\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	report, err := evaluateWithPool(t.Context(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"cat hello.txt", "test ! -f dirty-leftover.txt"},
		Timeout:  30 * time.Second,
	}, pool)
	if err != nil {
		t.Fatalf("evaluateWithPool after corruption failed: %v", err)
	}
	if !report.Passed || report.DirtyAfterEval {
		t.Fatalf("expected clean pass after slot recovery, got %+v", report)
	}
	if strings.TrimSpace(report.Checks[0].Output) != "committed-content" {
		t.Fatalf("unexpected content after recovery: %q", report.Checks[0].Output)
	}
	if report.CommitSHA != commitSHA || report.TreeSHA != treeSHA {
		t.Fatalf("unexpected commit/tree after recovery: (%s,%s) want (%s,%s)", report.CommitSHA, report.TreeSHA, commitSHA, treeSHA)
	}
}

func TestSlotPoolFailClosedOnSymlinks(t *testing.T) {
	t.Parallel()
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	commonDir, err := resolveRepoCommonGitDir(t.Context(), repoDir)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("slot directory is symlink", func(t *testing.T) {
		t.Parallel()
		baseDir := filepath.Join(t.TempDir(), "eval-slots")
		repoSlotDir := filepath.Join(baseDir, repoSlotHash(commonDir))
		if err := os.MkdirAll(repoSlotDir, 0o700); err != nil {
			t.Fatal(err)
		}

		victimDir := t.TempDir()
		victimFile := filepath.Join(victimDir, "keep.txt")
		if err := os.WriteFile(victimFile, []byte("precious\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victimDir, filepath.Join(repoSlotDir, "slot-0")); err != nil {
			t.Fatal(err)
		}

		pool := newSlotPool(baseDir)
		if _, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA); !errors.Is(err, errSlotSymlink) {
			t.Fatalf("expected errSlotSymlink, got %v", err)
		}
		if data, readErr := os.ReadFile(victimFile); readErr != nil || string(data) != "precious\n" {
			t.Fatalf("symlink target was modified: err=%v data=%q", readErr, string(data))
		}
	})

	t.Run("repo hash parent inside eval-slots is symlink", func(t *testing.T) {
		t.Parallel()
		baseDir := filepath.Join(t.TempDir(), "eval-slots")
		if err := os.MkdirAll(baseDir, 0o700); err != nil {
			t.Fatal(err)
		}
		victimDir := t.TempDir()
		if err := os.Symlink(victimDir, filepath.Join(baseDir, repoSlotHash(commonDir))); err != nil {
			t.Fatal(err)
		}

		pool := newSlotPool(baseDir)
		if _, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA); !errors.Is(err, errSlotSymlink) {
			t.Fatalf("expected errSlotSymlink for repo slot dir, got %v", err)
		}
		if _, statErr := os.Stat(victimDir); statErr != nil {
			t.Fatalf("symlink target dir was modified: %v", statErr)
		}
	})

	t.Run("eval-slots base dir is symlink", func(t *testing.T) {
		t.Parallel()
		victimDir := t.TempDir()
		symlinkBase := filepath.Join(t.TempDir(), "eval-slots")
		if err := os.Symlink(victimDir, symlinkBase); err != nil {
			t.Fatal(err)
		}

		pool := newSlotPool(symlinkBase)
		if _, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA); !errors.Is(err, errSlotSymlink) {
			t.Fatalf("expected errSlotSymlink for base dir, got %v", err)
		}
		if _, statErr := os.Stat(victimDir); statErr != nil {
			t.Fatalf("symlink base target dir was modified: %v", statErr)
		}
	})

	t.Run("lock file is symlink", func(t *testing.T) {
		t.Parallel()
		baseDir := filepath.Join(t.TempDir(), "eval-slots")
		repoSlotDir := filepath.Join(baseDir, repoSlotHash(commonDir))
		if err := os.MkdirAll(repoSlotDir, 0o700); err != nil {
			t.Fatal(err)
		}
		victimFile := filepath.Join(t.TempDir(), "victim.lock")
		if err := os.WriteFile(victimFile, []byte("untouched\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victimFile, filepath.Join(repoSlotDir, "slot-0.lock")); err != nil {
			t.Fatal(err)
		}

		pool := newSlotPool(baseDir)
		if _, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA); !errors.Is(err, errSlotSymlink) {
			t.Fatalf("expected errSlotSymlink for lock file, got %v", err)
		}
		if data, readErr := os.ReadFile(victimFile); readErr != nil || string(data) != "untouched\n" {
			t.Fatalf("symlink lock target was modified: err=%v data=%q", readErr, string(data))
		}
	})

	t.Run("slot .git is symlink", func(t *testing.T) {
		t.Parallel()
		baseDir := filepath.Join(t.TempDir(), "eval-slots")
		slotDir := filepath.Join(baseDir, repoSlotHash(commonDir), "slot-0")
		if err := os.MkdirAll(slotDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(commonDir, filepath.Join(slotDir, ".git")); err != nil {
			t.Fatal(err)
		}

		pool := newSlotPool(baseDir)
		if _, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA); !errors.Is(err, errSlotSymlink) {
			t.Fatalf("expected errSlotSymlink for slot .git, got %v", err)
		}
	})
}

func TestSlotPoolRespectsExternalFlockAndContextCancel(t *testing.T) {
	t.Parallel()
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	commonDir, err := resolveRepoCommonGitDir(t.Context(), repoDir)
	if err != nil {
		t.Fatal(err)
	}
	baseDir := filepath.Join(t.TempDir(), "eval-slots")
	repoSlotDir := filepath.Join(baseDir, repoSlotHash(commonDir))
	if err := os.MkdirAll(repoSlotDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Hold an external OS flock on slot-0.lock to simulate another process.
	extLock, err := os.OpenFile(filepath.Join(repoSlotDir, "slot-0.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(extLock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = extLock.Close()
		t.Fatalf("external flock failed: %v", err)
	}
	defer func() {
		_ = syscall.Flock(int(extLock.Fd()), syscall.LOCK_UN)
		_ = extLock.Close()
	}()

	pool := newSlotPool(baseDir)
	pool.slotCount = defaultEvalSlotCount
	s1, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA)
	if err != nil {
		t.Fatalf("Acquire #1 failed: %v", err)
	}
	defer s1.Release(false)
	if filepath.Base(s1.Dir) != "slot-1" {
		t.Fatalf("expected Acquire to skip externally locked slot-0 and pick slot-1, got %s", s1.Dir)
	}

	// Acquire remaining two slots (slot-2 and slot-3).
	s2, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA)
	if err != nil {
		t.Fatalf("Acquire #2 failed: %v", err)
	}
	defer s2.Release(false)

	s3, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA)
	if err != nil {
		t.Fatalf("Acquire #3 failed: %v", err)
	}
	defer s3.Release(false)

	// All 4 slots are now occupied; 5th Acquire must respect ctx cancellation.
	waitCtx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	if _, err := pool.Acquire(waitCtx, repoDir, commitSHA, treeSHA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded when all 4 slots are busy, got %v", err)
	}

	// Releasing s1 allows immediate acquisition of slot-1.
	s1.Release(false)
	s4, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA)
	if err != nil {
		t.Fatalf("Acquire after release failed: %v", err)
	}
	defer s4.Release(false)
	if filepath.Base(s4.Dir) != "slot-1" {
		t.Fatalf("expected released slot-1 to be reused, got %s", s4.Dir)
	}
}

func TestSlotPoolCapsConcurrentAcquiresAtFour(t *testing.T) {
	t.Parallel()
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	pool := newSlotPool(filepath.Join(t.TempDir(), "eval-slots"))
	pool.slotCount = defaultEvalSlotCount

	const totalCalls = 6
	var (
		wg        sync.WaitGroup
		active    atomic.Int32
		maxActive atomic.Int32
		errs      []error
		mu        sync.Mutex
	)
	for i := 0; i < totalCalls; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			slot, acqErr := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA)
			if acqErr != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("acquire %d: %w", idx, acqErr))
				mu.Unlock()
				return
			}
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(150 * time.Millisecond)
			active.Add(-1)
			slot.Release(false)
		}(i)
	}
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("concurrent Acquire failed: %v", errs)
	}
	if got := maxActive.Load(); got > defaultEvalSlotCount || got < 2 {
		t.Fatalf("expected max active slots in [2,%d], got %d", defaultEvalSlotCount, got)
	}
}

func TestSlotPoolSixConcurrentCallsShareFourSlots(t *testing.T) {
	t.Parallel()
	repoDir, _, _ := initEvalTestRepo(t)
	pool := newSlotPool(filepath.Join(t.TempDir(), "eval-slots"))
	pool.slotCount = defaultEvalSlotCount

	beforeWT, err := gitOutput(t.Context(), repoDir, "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}

	const totalCalls = 6
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		seenSlots   = make(map[string]int)
		errs        []error
		dirtyPasses int
	)
	for i := 0; i < totalCalls; i++ {
		wg.Add(1)
		isMutating := i%3 == 2
		go func(idx int, mutate bool) {
			defer wg.Done()
			cmds := []string{"pwd", "sleep 0.05", "cat hello.txt"}
			if mutate {
				cmds = []string{"pwd", "sleep 0.05", fmt.Sprintf("echo dirty-%d > dirty-%d.txt", idx, idx)}
			}
			report, evalErr := evaluateWithPool(t.Context(), Request{
				RepoDir:  repoDir,
				Ref:      "HEAD",
				Commands: cmds,
				Timeout:  30 * time.Second,
			}, pool)

			mu.Lock()
			defer mu.Unlock()
			if evalErr != nil {
				errs = append(errs, fmt.Errorf("call %d error: %w", idx, evalErr))
				return
			}
			seenSlots[filepath.Base(strings.TrimSpace(report.Checks[0].Output))]++
			if mutate {
				if report.Passed || !report.DirtyAfterEval {
					errs = append(errs, fmt.Errorf("call %d expected dirty failure, got %+v", idx, report))
				} else {
					dirtyPasses++
				}
			} else if !report.Passed || report.DirtyAfterEval {
				errs = append(errs, fmt.Errorf("call %d expected clean pass, got %+v", idx, report))
			}
		}(i, isMutating)
	}
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("concurrent evaluations failed: %v", errs)
	}
	if dirtyPasses != 2 {
		t.Fatalf("expected 2 mutating calls caught by verifyReadOnlyInvariant, got %d", dirtyPasses)
	}
	if len(seenSlots) == 0 || len(seenSlots) > defaultEvalSlotCount {
		t.Fatalf("expected 1..%d distinct slots, got %v", defaultEvalSlotCount, seenSlots)
	}
	for name := range seenSlots {
		if !strings.HasPrefix(name, "slot-") {
			t.Fatalf("unexpected slot name %q", name)
		}
	}

	// Follow-up clean evaluation must succeed cleanly (confirming defer reset cleaned mutated slots).
	followUp, err := evaluateWithPool(t.Context(), Request{
		RepoDir:  repoDir,
		Ref:      "HEAD",
		Commands: []string{"cat hello.txt"},
		Timeout:  30 * time.Second,
	}, pool)
	if err != nil || !followUp.Passed || followUp.DirtyAfterEval {
		t.Fatalf("follow-up clean eval failed: err=%v report=%+v", err, followUp)
	}

	afterWT, err := gitOutput(t.Context(), repoDir, "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if afterWT != beforeWT {
		t.Fatalf("git worktree list changed:\nbefore:\n%s\nafter:\n%s", beforeWT, afterWT)
	}
}

func TestSlotPoolCleansOnlyStaleOrphanedCtxEvalWorktrees(t *testing.T) {
	t.Parallel()
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", repoDir,
			"-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.Getenv("HOME"),
			"LC_ALL=C",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	tmpRoot := t.TempDir()
	userWT := filepath.Join(tmpRoot, "user-active-wt")
	freshEvalWT := filepath.Join(tmpRoot, "ctx-eval-fresh-wt")
	staleEvalWT := filepath.Join(tmpRoot, "ctx-eval-stale-wt")
	brokenEvalWT := filepath.Join(tmpRoot, "ctx-eval-broken-wt")
	lockedEvalWT := filepath.Join(tmpRoot, "ctx-eval-locked-wt")

	git("worktree", "add", "-b", "feat-user", userWT, "HEAD")
	git("worktree", "add", "--detach", freshEvalWT, commitSHA)
	git("worktree", "add", "--detach", staleEvalWT, commitSHA)
	git("worktree", "add", "--detach", brokenEvalWT, commitSHA)
	git("worktree", "add", "--detach", lockedEvalWT, commitSHA)
	defer func() {
		_, _ = gitRaw(context.Background(), repoDir, "worktree", "remove", "--force", userWT)
		_, _ = gitRaw(context.Background(), repoDir, "worktree", "remove", "--force", freshEvalWT)
		_, _ = gitRaw(context.Background(), repoDir, "worktree", "remove", "--force", lockedEvalWT)
	}()

	// Simulate broken ctx-eval worktree whose checkout directory disappeared.
	if err := os.RemoveAll(brokenEvalWT); err != nil {
		t.Fatal(err)
	}

	commonDir, err := resolveRepoCommonGitDir(t.Context(), repoDir)
	if err != nil {
		t.Fatal(err)
	}
	wtMetaDir := filepath.Join(commonDir, "worktrees")
	oldTime := time.Now().Add(-30 * time.Minute)
	backdate := func(name string) {
		t.Helper()
		dir := filepath.Join(wtMetaDir, name)
		_ = os.Chtimes(filepath.Join(dir, "gitdir"), oldTime, oldTime)
		_ = os.Chtimes(dir, oldTime, oldTime)
	}
	// Mark lockedEvalWT as locked and backdate stale/broken/locked entries.
	if err := os.WriteFile(filepath.Join(wtMetaDir, "ctx-eval-locked-wt", "locked"), []byte("busy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backdate("ctx-eval-stale-wt")
	backdate("ctx-eval-broken-wt")
	backdate("ctx-eval-locked-wt")

	pool := newSlotPool(filepath.Join(t.TempDir(), "eval-slots"))
	slot, err := pool.Acquire(t.Context(), repoDir, commitSHA, treeSHA)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	slot.Release(false)

	// Stale and broken ctx-eval entries must be cleaned up.
	if _, err := os.Stat(filepath.Join(wtMetaDir, "ctx-eval-stale-wt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale ctx-eval metadata to be removed, err=%v", err)
	}
	if _, err := os.Stat(staleEvalWT); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale ctx-eval checkout dir to be removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(wtMetaDir, "ctx-eval-broken-wt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected broken ctx-eval metadata to be removed, err=%v", err)
	}

	// Active user worktree, fresh ctx-eval, and locked ctx-eval must remain intact.
	for _, keep := range []string{"user-active-wt", "ctx-eval-fresh-wt", "ctx-eval-locked-wt"} {
		if _, err := os.Stat(filepath.Join(wtMetaDir, keep)); err != nil {
			t.Fatalf("expected %s worktree metadata to be preserved: %v", keep, err)
		}
	}
	if _, err := os.Stat(userWT); err != nil {
		t.Fatalf("expected active user worktree dir to be preserved: %v", err)
	}

	// Verify 0700 permissions on eval-slots, repo dir, and slot dir.
	for _, p := range []string{pool.baseDir, filepath.Dir(slot.Dir), slot.Dir} {
		info, statErr := os.Lstat(p)
		if statErr != nil {
			t.Fatalf("Lstat %s failed: %v", p, statErr)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("expected 0700 permissions on %s, got %o", p, info.Mode().Perm())
		}
	}
}

func TestSlotPoolExternalBusyDoesNotCloseNotifyOrBusySpin(t *testing.T) {
	t.Parallel()
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	commonDir, err := resolveRepoCommonGitDir(t.Context(), repoDir)
	if err != nil {
		t.Fatal(err)
	}
	baseDir := filepath.Join(t.TempDir(), "eval-slots")
	repoSlotDir := filepath.Join(baseDir, repoSlotHash(commonDir))
	if err := os.MkdirAll(repoSlotDir, 0o700); err != nil {
		t.Fatal(err)
	}

	pool := newSlotPool(baseDir)
	pool.slotCount = 2
	var extLocks []*os.File
	defer func() {
		for _, f := range extLocks {
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			_ = f.Close()
		}
	}()
	for i := 0; i < pool.slotCount; i++ {
		lockPath := filepath.Join(repoSlotDir, fmt.Sprintf("slot-%d.lock", i))
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = f.Close()
			t.Fatalf("external flock slot-%d: %v", i, err)
		}
		extLocks = append(extLocks, f)
	}

	pool.mu.Lock()
	notifyBefore := pool.notify
	pool.mu.Unlock()

	waitCtx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := pool.Acquire(waitCtx, repoDir, commitSHA, treeSHA); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded when all slots externally locked, got %v", err)
	}

	pool.mu.Lock()
	notifyAfter := pool.notify
	inUseLen := len(pool.inUse)
	pool.mu.Unlock()
	if notifyAfter != notifyBefore {
		t.Fatal("p.notify was rotated on external busy flock (causes 100% CPU busy-spin)")
	}
	select {
	case <-notifyBefore:
		t.Fatal("p.notify was closed on external busy flock (causes 100% CPU busy-spin)")
	default:
	}
	if inUseLen != 0 {
		t.Fatalf("expected p.inUse to be empty after busy unclaim, got %d", inUseLen)
	}
}

func TestResolvePoolSlotCountDefaultsToThreeOrFour(t *testing.T) {
	t.Parallel()
	noEnv := func(string) (string, bool) { return "", false }
	for _, tc := range []struct {
		cpus int
		want int
	}{
		{cpus: 1, want: 3},
		{cpus: 4, want: 3},
		{cpus: 8, want: 3},
		{cpus: 11, want: 3},
		{cpus: 12, want: 4},
		{cpus: 16, want: 4},
	} {
		if got := resolvePoolSlotCount(tc.cpus, noEnv); got != tc.want {
			t.Fatalf("resolvePoolSlotCount(%d, noEnv) = %d, want %d", tc.cpus, got, tc.want)
		}
	}
	override := func(k string) (string, bool) {
		if k == evalSlotsEnvKey {
			return "2", true
		}
		return "", false
	}
	if got := resolvePoolSlotCount(16, override); got != 2 {
		t.Fatalf("resolvePoolSlotCount(16, override=2) = %d, want 2", got)
	}
}
