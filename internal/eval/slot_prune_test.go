package eval

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

func createTestRepoSlotDir(t *testing.T, slotsRoot, name string, slotAlternates map[string]string, lockNames []string) string {
	t.Helper()
	repoSlotDir := filepath.Join(slotsRoot, name)
	if err := os.MkdirAll(repoSlotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for slotName, altTarget := range slotAlternates {
		slotDir := filepath.Join(repoSlotDir, slotName)
		if altTarget == "" {
			if err := os.MkdirAll(slotDir, 0o700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		infoDir := filepath.Join(slotDir, ".git", "objects", "info")
		if err := os.MkdirAll(infoDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(infoDir, "alternates"), []byte(altTarget+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, lockName := range lockNames {
		if err := os.WriteFile(filepath.Join(repoSlotDir, lockName), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return repoSlotDir
}

func TestPruneStaleRepoSlotDirsRemovesDeadAndPreservesLive(t *testing.T) {
	slotsRoot := filepath.Join(t.TempDir(), "eval-slots")
	liveObjects := filepath.Join(t.TempDir(), "live-repo", ".git", "objects")
	if err := os.MkdirAll(liveObjects, 0o700); err != nil {
		t.Fatal(err)
	}
	deadObjects := filepath.Join(t.TempDir(), "deleted-repo", ".git", "objects")

	deadDir := createTestRepoSlotDir(t, slotsRoot, "dead-repo", map[string]string{
		"slot-0": deadObjects,
	}, []string{"slot-0.lock"})
	liveDir := createTestRepoSlotDir(t, slotsRoot, "live-repo", map[string]string{
		"slot-0": liveObjects,
	}, []string{"slot-0.lock"})
	skipDir := createTestRepoSlotDir(t, slotsRoot, "skip-repo", map[string]string{
		"slot-0": deadObjects,
	}, []string{"slot-0.lock"})
	emptyDir := createTestRepoSlotDir(t, slotsRoot, "empty-repo", map[string]string{
		"slot-0": "",
	}, []string{"slot-0.lock"})

	pool := newSlotPool(slotsRoot)
	pruned := pool.pruneStaleRepoSlotDirs(slotsRoot, skipDir)
	if pruned != 1 {
		t.Fatalf("expected 1 pruned repo slot dir, got %d", pruned)
	}

	if _, err := os.Stat(deadDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected dead repo slot dir to be removed, stat err=%v", err)
	}
	for name, dir := range map[string]string{
		"live":  liveDir,
		"skip":  skipDir,
		"empty": emptyDir,
	} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("expected %s repo slot dir to be preserved: %v", name, err)
		}
	}
}

func TestPruneStaleRepoSlotDirsSkipsLockedRepo(t *testing.T) {
	slotsRoot := filepath.Join(t.TempDir(), "eval-slots")
	deadObjects := filepath.Join(t.TempDir(), "deleted-repo", ".git", "objects")

	extLockedDir := createTestRepoSlotDir(t, slotsRoot, "ext-locked", map[string]string{
		"slot-0": deadObjects,
	}, []string{"slot-0.lock", "slot-1.lock"})
	inProcessDir := createTestRepoSlotDir(t, slotsRoot, "in-process", map[string]string{
		"slot-0": deadObjects,
	}, []string{"slot-0.lock"})

	fl := flock.New(filepath.Join(extLockedDir, "slot-1.lock"))
	locked, err := fl.TryLock()
	if err != nil || !locked {
		t.Fatalf("expected external lock acquisition, locked=%v err=%v", locked, err)
	}
	defer func() { _ = fl.Unlock() }()

	pool := newSlotPool(slotsRoot)
	inProcessSlot := filepath.Join(inProcessDir, "slot-0")
	if !pool.tryClaimInProcess(inProcessSlot) {
		t.Fatal("expected in-process claim to succeed")
	}

	if pruned := pool.pruneStaleRepoSlotDirs(slotsRoot, ""); pruned != 0 {
		t.Fatalf("expected 0 pruned dirs while locks are held, got %d", pruned)
	}
	if _, err := os.Stat(extLockedDir); err != nil {
		t.Fatalf("expected externally locked dir to remain: %v", err)
	}
	if _, err := os.Stat(inProcessDir); err != nil {
		t.Fatalf("expected in-process locked dir to remain: %v", err)
	}

	// Release both locks and verify pruning now removes both stale directories.
	if err := fl.Unlock(); err != nil {
		t.Fatalf("unlock failed: %v", err)
	}
	pool.unclaimInProcess(inProcessSlot, false)

	if pruned := pool.pruneStaleRepoSlotDirs(slotsRoot, ""); pruned != 2 {
		t.Fatalf("expected 2 pruned dirs after locks released, got %d", pruned)
	}
	for _, dir := range []string{extLockedDir, inProcessDir} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be removed after unlock, err=%v", dir, err)
		}
	}
}

func TestPruneStaleRepoSlotDirsFailClosedOnSymlinks(t *testing.T) {
	slotsRoot := filepath.Join(t.TempDir(), "eval-slots")
	if err := os.MkdirAll(slotsRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	deadObjects := filepath.Join(t.TempDir(), "deleted-repo", ".git", "objects")

	// Case 1: repo slot dir itself is a symlink to a victim dir.
	victimDir := createTestRepoSlotDir(t, t.TempDir(), "victim", map[string]string{
		"slot-0": deadObjects,
	}, nil)
	victimMarker := filepath.Join(victimDir, "keep.txt")
	if err := os.WriteFile(victimMarker, []byte("precious\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victimDir, filepath.Join(slotsRoot, "symlink-repo")); err != nil {
		t.Fatal(err)
	}

	// Case 2: lock file inside a dead repo slot dir is a symlink.
	symlinkLockDir := createTestRepoSlotDir(t, slotsRoot, "symlink-lock-repo", map[string]string{
		"slot-0": deadObjects,
	}, nil)
	victimLock := filepath.Join(t.TempDir(), "victim.lock")
	if err := os.WriteFile(victimLock, []byte("untouched\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victimLock, filepath.Join(symlinkLockDir, "slot-0.lock")); err != nil {
		t.Fatal(err)
	}

	pool := newSlotPool(slotsRoot)
	if pruned := pool.pruneStaleRepoSlotDirs(slotsRoot, ""); pruned != 0 {
		t.Fatalf("expected 0 pruned dirs when symlinks are present, got %d", pruned)
	}
	if data, err := os.ReadFile(victimMarker); err != nil || string(data) != "precious\n" {
		t.Fatalf("symlink repo target was affected: err=%v data=%q", err, string(data))
	}
	if _, err := os.Stat(symlinkLockDir); err != nil {
		t.Fatalf("expected dir with symlink lock to be preserved: %v", err)
	}
}

func TestPruneStaleRepoSlotDirsMultipleSlotsAndAlternates(t *testing.T) {
	slotsRoot := filepath.Join(t.TempDir(), "eval-slots")
	liveObjects := filepath.Join(t.TempDir(), "live", ".git", "objects")
	if err := os.MkdirAll(liveObjects, 0o700); err != nil {
		t.Fatal(err)
	}
	deadObjects := filepath.Join(t.TempDir(), "dead", ".git", "objects")

	mixedDir := createTestRepoSlotDir(t, slotsRoot, "mixed-repo", map[string]string{
		"slot-0": deadObjects,
		"slot-1": liveObjects,
	}, []string{"slot-0.lock", "slot-1.lock"})

	partialInitDeadDir := createTestRepoSlotDir(t, slotsRoot, "partial-dead-repo", map[string]string{
		"slot-0": deadObjects,
		"slot-1": "",
	}, []string{"slot-0.lock"})

	pool := newSlotPool(slotsRoot)
	if pruned := pool.pruneStaleRepoSlotDirs(slotsRoot, ""); pruned != 1 {
		t.Fatalf("expected 1 pruned dir (partial-dead-repo), got %d", pruned)
	}
	if _, err := os.Stat(mixedDir); err != nil {
		t.Fatalf("expected mixed-repo with a live alternate to be preserved: %v", err)
	}
	if _, err := os.Stat(partialInitDeadDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected partial-dead-repo to be removed, err=%v", err)
	}
}

func TestPruneStaleRepoSlotDirsTriggeredOnAcquire(t *testing.T) {
	slotsRoot := filepath.Join(t.TempDir(), "eval-slots")

	repoA, commitA, treeA := initEvalTestRepo(t)
	commonA, err := resolveRepoCommonGitDir(t.Context(), repoA)
	if err != nil {
		t.Fatal(err)
	}
	pool1 := newSlotPool(slotsRoot)
	slotA, err := pool1.Acquire(t.Context(), repoA, commitA, treeA)
	if err != nil {
		t.Fatalf("Acquire repoA failed: %v", err)
	}
	slotA.Release(false)

	repoASlotDir := filepath.Join(slotsRoot, repoSlotHash(commonA))
	if _, err := os.Stat(repoASlotDir); err != nil {
		t.Fatalf("expected repoA slot dir to exist before deletion: %v", err)
	}

	// Remove repoA so its slot dir becomes stale.
	if err := os.RemoveAll(repoA); err != nil {
		t.Fatal(err)
	}

	repoB, commitB, treeB := initEvalTestRepo(t)
	commonB, err := resolveRepoCommonGitDir(t.Context(), repoB)
	if err != nil {
		t.Fatal(err)
	}
	pool2 := newSlotPool(slotsRoot)
	slotB, err := pool2.Acquire(t.Context(), repoB, commitB, treeB)
	if err != nil {
		t.Fatalf("Acquire repoB failed: %v", err)
	}
	defer slotB.Release(false)

	if _, err := os.Stat(repoASlotDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected Acquire on repoB to prune stale repoA slot dir, stat err=%v", err)
	}
	repoBSlotDir := filepath.Join(slotsRoot, repoSlotHash(commonB))
	if _, err := os.Stat(repoBSlotDir); err != nil {
		t.Fatalf("expected repoB slot dir to remain intact: %v", err)
	}
}

func testSHA256Hex(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("%x", sum)
}

func TestPruneWebModulesCacheRemovesExpiredExcessAndStaleStages(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), webModulesCacheDirName)
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	mkEntry := func(name string, age time.Duration) string {
		t.Helper()
		dir := filepath.Join(cacheRoot, name)
		if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0o700); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(-age)
		if err := os.Chtimes(dir, mt, mt); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	expiredA := mkEntry(testSHA256Hex("expired-a"), 10*24*time.Hour)
	keepExpired := mkEntry(testSHA256Hex("keep-expired"), 10*24*time.Hour)
	freshNewest := mkEntry(testSHA256Hex("fresh-1"), 1*time.Hour)
	freshSecond := mkEntry(testSHA256Hex("fresh-2"), 2*time.Hour)
	freshExcess := mkEntry(testSHA256Hex("fresh-3"), 3*time.Hour)
	staleStage := mkEntry("stage-stale", 2*time.Hour)
	freshStage := mkEntry("stage-fresh", 5*time.Minute)

	// Symlink entry with a valid hex name must be ignored fail-closed.
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	victimFile := filepath.Join(victim, "keep.txt")
	if err := os.WriteFile(victimFile, []byte("precious\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkEntry := filepath.Join(cacheRoot, testSHA256Hex("symlink"))
	if err := os.Symlink(victim, symlinkEntry); err != nil {
		t.Fatal(err)
	}

	pruned := pruneWebModulesCache(
		cacheRoot,
		now,
		7*24*time.Hour,
		3,
		30*time.Minute,
		filepath.Base(keepExpired),
	)
	if pruned != 3 {
		t.Fatalf("expected 3 pruned entries (expiredA, freshExcess, staleStage), got %d", pruned)
	}

	for name, path := range map[string]string{
		"expiredA":    expiredA,
		"freshExcess": freshExcess,
		"staleStage":  staleStage,
	} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be pruned, stat err=%v", name, err)
		}
	}
	for name, path := range map[string]string{
		"keepExpired": keepExpired,
		"freshNewest": freshNewest,
		"freshSecond": freshSecond,
		"freshStage":  freshStage,
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %s to be preserved, err=%v", name, err)
		}
	}
	if data, err := os.ReadFile(victimFile); err != nil || string(data) != "precious\n" {
		t.Fatalf("symlink target was modified: err=%v data=%q", err, string(data))
	}
}

func TestPruneWebModulesCacheTriggeredOnAcquireAndStore(t *testing.T) {
	slotsRoot := filepath.Join(t.TempDir(), "eval-slots")
	cacheRoot := filepath.Join(slotsRoot, webModulesCacheDirName)
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		t.Fatal(err)
	}

	oldHashDir := filepath.Join(cacheRoot, testSHA256Hex("very-old"))
	if err := os.MkdirAll(filepath.Join(oldHashDir, "node_modules"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-15 * 24 * time.Hour)
	if err := os.Chtimes(oldHashDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	repo, commit, tree := initEvalTestRepo(t)
	pool := newSlotPool(slotsRoot)
	slot, err := pool.Acquire(t.Context(), repo, commit, tree)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	slot.Release(false)

	if _, err := os.Stat(oldHashDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected Acquire GC to remove expired web-modules-cache entry, stat err=%v", err)
	}

	// Seed defaultWebModulesCacheMaxEntries fresh entries and store one more:
	// storeCachedSlotWebModules must prune the oldest excess entry.
	base := time.Now()
	var oldestPath string
	for i := 0; i < defaultWebModulesCacheMaxEntries; i++ {
		dir := filepath.Join(cacheRoot, testSHA256Hex(fmt.Sprintf("entry-%d", i)))
		if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0o700); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(-time.Duration(i+1) * time.Hour)
		if err := os.Chtimes(dir, mt, mt); err != nil {
			t.Fatal(err)
		}
		oldestPath = dir
	}

	srcWeb := filepath.Join(t.TempDir(), "web")
	if err := os.MkdirAll(filepath.Join(srcWeb, "node_modules"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcWeb, "node_modules", "marker"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	newHash := webLockHash{digest: sha256.Sum256([]byte("brand-new")), present: true}
	storeCachedSlotWebModules(t.Context(), slotsRoot, newHash, srcWeb)

	if _, err := os.Stat(oldestPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected oldest excess cache entry to be pruned on store, stat err=%v", err)
	}
	_, newEntryDir, _ := slotWebModulesCacheEntry(slotsRoot, newHash)
	if _, err := os.Stat(filepath.Join(newEntryDir, "node_modules", "marker")); err != nil {
		t.Fatalf("expected newly stored cache entry to exist: %v", err)
	}
}
