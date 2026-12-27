package coord

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
)

type testLogBuffer struct{ strings.Builder }

func (b *testLogBuffer) Tail(_ int) string { return b.String() }

func TestDispatchLogDiskLimitPreservesLiveOutput(t *testing.T) {
	var published int64
	store := NewLogStore(t.TempDir(), int64(len("[out] a\n")), func(id int64) { published = id }, func(size int) LogBuffer {
		if size != defaultCoordLogRingBytes {
			t.Fatalf("ring size = %d", size)
		}
		return &testLogBuffer{}
	})
	defer store.CloseAll()
	stream, path, err := store.Open(7)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected lazy log creation (no 0-byte file before write), stat err = %v", err)
	}
	stream.Append(coordinator.StreamStdout, "a\r\n")
	stream.Append(coordinator.StreamStderr, "b")
	if got, ok := store.Tail(7, 10); !ok || got != "[out] a\n[err] b\n" || published != 7 {
		t.Fatalf("live tail = %q, ok = %v, published = %d", got, ok, published)
	}
	store.CloseStream(7)
	stream.Append(coordinator.StreamStdout, "discard")
	if got, ok := store.Tail(7, 10); ok || got != "" {
		t.Fatalf("expected in-memory buffer released after CloseStream, got %q ok=%v", got, ok)
	}
	if store.Len() != 0 {
		t.Fatalf("expected LogStore streams empty after CloseStream, got %d", store.Len())
	}
	if got := stream.Tail(10); got != "" {
		t.Fatalf("expected closed stream Tail empty, got %q", got)
	}
	if got, err := ReadTailFromFile(path, 1); err != nil || got != "[coordinator] log file size limit reached; further output truncated" {
		t.Fatalf("disk tail = %q, %v", got, err)
	}
}

func TestLogStoreLazyFileCreationAndBufferReleaseOnClose(t *testing.T) {
	dir := t.TempDir()
	store := NewLogStore(dir, 0, nil, func(int) LogBuffer { return &testLogBuffer{} })
	defer store.CloseAll()

	// Pre-launch failure / zero-output run must never create a 0-byte log file.
	unused, unusedPath, err := store.Open(11)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unusedPath); !os.IsNotExist(err) {
		t.Fatalf("expected no log file after Open, stat err = %v", err)
	}
	unused.Close()
	if _, err := os.Stat(unusedPath); !os.IsNotExist(err) {
		t.Fatalf("expected no 0-byte log file after Close without writes, stat err = %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("expected stream detached on direct Close, len = %d", store.Len())
	}
	if got, err := ReadTailFromFile(unusedPath, 10); err != nil || got != "" {
		t.Fatalf("ReadTailFromFile on unwritten lazy log = %q, %v", got, err)
	}

	// First write creates the file with 0600 permissions; Close frees ring buffer while preserving disk reads.
	active, activePath, err := store.Open(12)
	if err != nil {
		t.Fatal(err)
	}
	if store.Len() != 1 {
		t.Fatalf("expected 1 active stream, got %d", store.Len())
	}
	active.Append(coordinator.StreamStdout, "line-1")
	active.Append(coordinator.StreamStderr, "line-2")
	info, err := os.Stat(activePath)
	if err != nil {
		t.Fatalf("expected log file created on first write: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("log file mode = %o, want 0600", info.Mode().Perm())
	}
	if got, ok := store.Tail(12, 10); !ok || got != "[out] line-1\n[err] line-2\n" {
		t.Fatalf("live tail = %q, ok = %v", got, ok)
	}

	active.Close()
	if store.Len() != 0 {
		t.Fatalf("expected LogStore empty after stream.Close, got %d", store.Len())
	}
	if got, ok := store.Tail(12, 10); ok || got != "" {
		t.Fatalf("expected memory buffer freed after Close, got %q ok=%v", got, ok)
	}
	if got, err := ReadTailFromFile(activePath, 10); err != nil || got != "[out] line-1\n[err] line-2" {
		t.Fatalf("disk fallback after buffer release = %q, %v", got, err)
	}
}

func TestWorktreePoolPruneOrphansSafetyAndCleanup(t *testing.T) {
	ctx := t.Context()
	repo, git := initPoolTestRepo(t)
	rt := &poolTestRuntime{}
	pool := NewWorktreePool(rt, 2)

	// 1. Pooled idle slot must be preserved.
	pooledWT, pooledBr, _, err := pool.Acquire(ctx, repo, "VRN-20", "R1", "agy", "main")
	if err != nil {
		t.Fatal(err)
	}
	if !pool.Release(ctx, repo.Path, pooledWT, pooledBr) {
		t.Fatal("expected pooled slot retained")
	}

	// 2. Active protected worktree must be preserved even if old and merged.
	activeWT, activeBr, _, err := pool.Acquire(ctx, repo, "VRN-21", "R1", "agy", "main")
	if err != nil {
		t.Fatal(err)
	}

	// 3. Completed unmerged worktree in PreserveUnmergedBranches must be preserved even if old.
	completedWT, completedBr, _, err := pool.Acquire(ctx, repo, "VRN-22", "R1", "agy", "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(completedWT, "completed.txt"), []byte("submitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", completedWT, "add", "completed.txt")
	git("-C", completedWT, "commit", "-m", "submitted work")

	// 4. Merged coord-* worktree must be pruned even before grace window.
	mergedWT, mergedBr, _, err := pool.Acquire(ctx, repo, "VRN-23", "R1", "agy", "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mergedWT, "merged.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", mergedWT, "add", "merged.txt")
	git("-C", mergedWT, "commit", "-m", "merged work")
	git("merge", "--ff-only", mergedBr)

	// 5. Detached leftover coord-* worktree (e.g. crashed pool) must be pruned.
	detachedWT := filepath.Join(repo.Path, ".worktrees", "coord-crashed-slot")
	git("worktree", "add", "--detach", detachedWT, "main")

	// 6. Unreferenced stray .worktrees/coord-* directory must be pruned.
	strayWT := filepath.Join(repo.Path, ".worktrees", "coord-stray-dir")
	if err := os.MkdirAll(strayWT, 0o755); err != nil {
		t.Fatal(err)
	}

	// 7. Unmerged abandoned coord-* worktree: kept before grace, pruned after grace.
	abandonedWT, abandonedBr, _, err := pool.Acquire(ctx, repo, "VRN-24", "R1", "agy", "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(abandonedWT, "wip.txt"), []byte("abandoned\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 7b. Freshly acquired in-flight worktree (HEAD == baseSHA, not yet registered in DB) must be preserved before grace.
	inflightWT, _, _, err := pool.Acquire(ctx, repo, "VRN-25", "R1", "agy", "main")
	if err != nil {
		t.Fatal(err)
	}

	// 8. Manual non-coord-* worktree and manual non-coord/* branch must NEVER be removed.
	manualWT := filepath.Join(repo.Path, ".worktrees", "vrn-1309-manual")
	git("worktree", "add", "-b", "work/vrn-1309-manual", manualWT, "main")
	manualBranchInCoordDir := filepath.Join(repo.Path, ".worktrees", "coord-manual-branch")
	git("worktree", "add", "-b", "feat/manual-branch", manualBranchInCoordDir, "main")

	baseNow := time.Now()
	opts := OrphanPruneOptions{
		ProtectedPaths:           map[string]struct{}{activeWT: {}},
		ProtectedBranches:        map[string]struct{}{activeBr: {}},
		PreserveUnmergedBranches: map[string]struct{}{completedBr: {}},
		TargetBranch:             "main",
		GraceWindow:              30 * time.Minute,
		Now:                      func() time.Time { return baseNow },
	}

	// First pass (within grace window): removes merged, detached, stray; preserves abandoned, in-flight, protected & manual.
	res1 := pool.PruneOrphans(ctx, repo.Path, opts)
	if len(res1.Removed) != 3 || !res1.Pruned {
		t.Fatalf("first prune pass = %+v, want 3 removed (merged, detached, stray)", res1)
	}
	assertPathsRemoved(t, mergedWT, detachedWT, strayWT)
	if out := git("branch", "--list", mergedBr); out != "" {
		t.Fatalf("expected merged branch %s deleted, got %q", mergedBr, out)
	}
	assertPathsExist(t, pooledWT, activeWT, completedWT, abandonedWT, inflightWT, manualWT, manualBranchInCoordDir)

	// Second pass (after grace window): removes abandoned & stale in-flight worktrees, still preserves active, completed, pooled, manual.
	opts.Now = func() time.Time { return baseNow.Add(time.Hour) }
	res2 := pool.PruneOrphans(ctx, repo.Path, opts)
	if len(res2.Removed) != 2 {
		t.Fatalf("second prune pass = %+v, want 2 removed (abandoned, stale inflight)", res2)
	}
	assertPathsRemoved(t, abandonedWT, inflightWT)
	if out := git("branch", "--list", abandonedBr); out != "" {
		t.Fatalf("expected abandoned branch %s deleted, got %q", abandonedBr, out)
	}
	assertPathsExist(t, pooledWT, activeWT, completedWT, manualWT, manualBranchInCoordDir)
}

func assertPathsRemoved(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed, stat err = %v", p, err)
		}
	}
}

func assertPathsExist(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected %s preserved: %v", p, err)
		}
	}
}
