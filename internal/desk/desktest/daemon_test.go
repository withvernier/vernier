package desktest

import (
	"context"
	"encoding/json"
	"errors"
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

func spawnDummyDaemonProcess(t *testing.T) (int, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dummy sleep daemon: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	return cmd.Process.Pid, done
}

func deadSubprocessPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run short subprocess: %v", err)
	}
	return cmd.Process.Pid
}

func TestWarmTestDaemon(t *testing.T) {
	cacheRoot := t.TempDir()
	var starts atomic.Int32
	var childDone <-chan struct{}

	cfg := WarmDaemonConfig{
		CacheRoot:  cacheRoot,
		SchemaHash: "a1b2c3d4e5f67890",
		StartFn: func(_ context.Context, dir string) (string, int, error) {
			starts.Add(1)
			sockDir := filepath.Join(dir, "sock")
			if err := os.MkdirAll(sockDir, 0o700); err != nil {
				return "", 0, err
			}
			pid, done := spawnDummyDaemonProcess(t)
			childDone = done
			return sockDir, pid, nil
		},
	}

	h1, err := EnsureWarmTestDaemon(t.Context(), cfg)
	if err != nil {
		t.Fatalf("cold EnsureWarmTestDaemon: %v", err)
	}
	if h1.Reused || starts.Load() != 1 {
		t.Fatalf("cold start Reused=%v starts=%d, want false / 1", h1.Reused, starts.Load())
	}

	metaPath := filepath.Join(h1.Dir, warmDaemonMetaFile)
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("read daemon.json: %v", err)
	}
	var meta warmDaemonMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("unmarshal daemon.json: %v", err)
	}
	if meta.PID != h1.PID || meta.SocketDir != h1.SocketDir || meta.SchemaHash != cfg.SchemaHash || meta.StartedAt.IsZero() {
		t.Fatalf("unexpected daemon.json metadata: %+v", meta)
	}

	t0 := time.Now()
	h2, err := EnsureWarmTestDaemon(t.Context(), cfg)
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("warm EnsureWarmTestDaemon: %v", err)
	}
	if !h2.Reused || h2.PID != h1.PID || h2.SocketDir != h1.SocketDir || h2.Dir != h1.Dir {
		t.Fatalf("reused handle mismatch: got %+v, want %+v", h2, h1)
	}
	if starts.Load() != 1 {
		t.Fatalf("StartFn called again on warm attach: count=%d", starts.Load())
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("warm attach too slow: %v > 50ms", elapsed)
	}

	if err := h2.Stop(); err != nil {
		t.Fatalf("Stop(): %v", err)
	}
	select {
	case <-childDone:
	case <-time.After(3 * time.Second):
		t.Fatal("expected daemon process to exit after Stop()")
	}
	if _, err := os.Stat(metaPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected daemon.json removed after Stop(), err=%v", err)
	}
}

func TestWarmTestDaemonConcurrentBootstrap(t *testing.T) {
	cacheRoot := t.TempDir()
	var starts atomic.Int32

	cfg := WarmDaemonConfig{
		CacheRoot:  cacheRoot,
		SchemaHash: "conc_hash-0123",
		StartFn: func(_ context.Context, dir string) (string, int, error) {
			starts.Add(1)
			time.Sleep(40 * time.Millisecond)
			sockDir := filepath.Join(dir, "sock")
			if err := os.MkdirAll(sockDir, 0o700); err != nil {
				return "", 0, err
			}
			pid, _ := spawnDummyDaemonProcess(t)
			return sockDir, pid, nil
		},
	}

	const workers = 8
	handles := make([]*WarmDaemonHandle, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startBarrier
			handles[idx], errs[idx] = EnsureWarmTestDaemon(t.Context(), cfg)
		}(i)
	}
	close(startBarrier)
	wg.Wait()

	if starts.Load() != 1 {
		t.Fatalf("StartFn calls under concurrency = %d, want 1", starts.Load())
	}
	coldCount, reusedCount, wantPID, wantSock := 0, 0, 0, ""
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		h := handles[i]
		if wantPID == 0 {
			wantPID, wantSock = h.PID, h.SocketDir
		}
		if h.PID != wantPID || h.SocketDir != wantSock {
			t.Fatalf("worker %d got (%d, %q), want (%d, %q)", i, h.PID, h.SocketDir, wantPID, wantSock)
		}
		if h.Reused {
			reusedCount++
		} else {
			coldCount++
		}
	}
	if coldCount != 1 || reusedCount != workers-1 {
		t.Fatalf("cold=%d reused=%d, want 1 and %d", coldCount, reusedCount, workers-1)
	}
}

func TestWarmTestDaemonDeadPIDRestart(t *testing.T) {
	cacheRoot := t.TempDir()
	hash := "deadpid012345678"
	dir := filepath.Join(cacheRoot, warmDaemonPrefix+hash)
	if err := os.MkdirAll(filepath.Join(dir, "postgres"), 0o700); err != nil {
		t.Fatal(err)
	}
	staleMarker := filepath.Join(dir, "stale.marker")
	if err := os.WriteFile(staleMarker, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadPID := deadSubprocessPID(t)
	if err := writeWarmDaemonMetadataAtomic(dir, warmDaemonMetadata{
		PID:        deadPID,
		SocketDir:  dir,
		SchemaHash: hash,
		StartedAt:  time.Now().Add(-time.Hour).UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	var starts atomic.Int32
	h, err := EnsureWarmTestDaemon(t.Context(), WarmDaemonConfig{
		CacheRoot:  cacheRoot,
		SchemaHash: hash,
		StartFn: func(_ context.Context, d string) (string, int, error) {
			starts.Add(1)
			pid, _ := spawnDummyDaemonProcess(t)
			return d, pid, nil
		},
	})
	if err != nil {
		t.Fatalf("EnsureWarmTestDaemon after dead PID: %v", err)
	}
	if h.Reused || starts.Load() != 1 || h.PID == deadPID {
		t.Fatalf("unexpected restart result: Reused=%v starts=%d pid=%d deadPID=%d", h.Reused, starts.Load(), h.PID, deadPID)
	}
	if _, err := os.Stat(staleMarker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale marker cleaned up before restart, err=%v", err)
	}
}

func TestWarmTestDaemonUnhealthySocketRestart(t *testing.T) {
	cacheRoot := t.TempDir()
	var starts atomic.Int32
	var firstDone <-chan struct{}

	cfg := WarmDaemonConfig{
		CacheRoot:  cacheRoot,
		SchemaHash: "unhealthy_sock01",
		StartFn: func(_ context.Context, dir string) (string, int, error) {
			n := starts.Add(1)
			sockDir := filepath.Join(dir, "sock")
			if err := os.MkdirAll(sockDir, 0o700); err != nil {
				return "", 0, err
			}
			pid, done := spawnDummyDaemonProcess(t)
			if n == 1 {
				firstDone = done
			}
			return sockDir, pid, nil
		},
	}

	h1, err := EnsureWarmTestDaemon(t.Context(), cfg)
	if err != nil {
		t.Fatalf("initial start: %v", err)
	}
	if err := os.RemoveAll(h1.SocketDir); err != nil {
		t.Fatal(err)
	}

	h2, err := EnsureWarmTestDaemon(t.Context(), cfg)
	if err != nil {
		t.Fatalf("restart after unhealthy socket: %v", err)
	}
	if h2.Reused || h2.PID == h1.PID || starts.Load() != 2 {
		t.Fatalf("expected clean restart: Reused=%v h1=%d h2=%d starts=%d", h2.Reused, h1.PID, h2.PID, starts.Load())
	}
	select {
	case <-firstDone:
	case <-time.After(3 * time.Second):
		t.Fatal("expected stale unhealthy daemon PID to be terminated")
	}
}

func TestWarmTestDaemonInvalidSchemaHash(t *testing.T) {
	cacheRoot := t.TempDir()
	var starts atomic.Int32
	badHashes := []string{
		"", "abc", "../evil", "../../etc/passwd", "a/b/c",
		"a\\b\\c", "UPPER123", "dead.beef", "dead beef", strings.Repeat("a", 65),
	}
	for _, bad := range badHashes {
		_, err := EnsureWarmTestDaemon(t.Context(), WarmDaemonConfig{
			CacheRoot:  cacheRoot,
			SchemaHash: bad,
			StartFn: func(_ context.Context, dir string) (string, int, error) {
				starts.Add(1)
				return dir, os.Getpid(), nil
			},
		})
		if err == nil {
			t.Fatalf("expected error for invalid schema hash %q", bad)
		}
	}
	if starts.Load() != 0 {
		t.Fatalf("StartFn must never run for invalid hashes, calls=%d", starts.Load())
	}

	longHash := strings.Repeat("a1b2", 16)
	h, err := EnsureWarmTestDaemon(t.Context(), WarmDaemonConfig{
		CacheRoot:  cacheRoot,
		SchemaHash: longHash,
		StartFn: func(_ context.Context, dir string) (string, int, error) {
			pid, _ := spawnDummyDaemonProcess(t)
			return dir, pid, nil
		},
	})
	if err != nil {
		t.Fatalf("valid 64-char schema hash failed: %v", err)
	}
	if wantBase := warmDaemonPrefix + longHash[:16]; filepath.Base(h.Dir) != wantBase {
		t.Fatalf("dir base = %q, want %q", filepath.Base(h.Dir), wantBase)
	}
}

func TestWarmTestDaemonPruneStale(t *testing.T) {
	cacheRoot := t.TempDir()
	keepHash, oldHash, deadHash := "keep0123456789ab", "old0123456789abc", "dead0123456789ab"

	keepHandle, err := EnsureWarmTestDaemon(t.Context(), WarmDaemonConfig{
		CacheRoot:  cacheRoot,
		SchemaHash: keepHash,
		StartFn: func(_ context.Context, dir string) (string, int, error) {
			pid, _ := spawnDummyDaemonProcess(t)
			return dir, pid, nil
		},
	})
	if err != nil {
		t.Fatalf("start keepHash daemon: %v", err)
	}

	var oldDone <-chan struct{}
	oldHandle, err := EnsureWarmTestDaemon(t.Context(), WarmDaemonConfig{
		CacheRoot:  cacheRoot,
		SchemaHash: oldHash,
		StartFn: func(_ context.Context, dir string) (string, int, error) {
			pid, done := spawnDummyDaemonProcess(t)
			oldDone = done
			return dir, pid, nil
		},
	})
	if err != nil {
		t.Fatalf("start oldHash daemon: %v", err)
	}

	deadDir := filepath.Join(cacheRoot, warmDaemonPrefix+deadHash)
	if err := os.MkdirAll(deadDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeWarmDaemonMetadataAtomic(deadDir, warmDaemonMetadata{
		PID: deadSubprocessPID(t), SocketDir: deadDir, SchemaHash: deadHash, StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	corruptDir := filepath.Join(cacheRoot, warmDaemonPrefix+"corrupt1")
	unrelatedDir := filepath.Join(cacheRoot, "other-cache")
	for _, d := range []string{corruptDir, unrelatedDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	symlinkDir := filepath.Join(cacheRoot, warmDaemonPrefix+"symlink")
	if err := os.Symlink(unrelatedDir, symlinkDir); err != nil {
		t.Fatal(err)
	}

	if pruned := PruneStaleWarmDaemons(cacheRoot, keepHash); pruned != 3 {
		t.Fatalf("PruneStaleWarmDaemons() = %d, want 3", pruned)
	}
	select {
	case <-oldDone:
	case <-time.After(3 * time.Second):
		t.Fatal("expected oldHash daemon process to be stopped by PruneStaleWarmDaemons")
	}
	if err := syscall.Kill(keepHandle.PID, 0); err != nil {
		t.Fatalf("expected keepHash daemon PID %d alive, kill err=%v", keepHandle.PID, err)
	}
	for _, removed := range []string{oldHandle.Dir, deadDir, corruptDir} {
		if _, err := os.Stat(removed); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s pruned, stat err=%v", removed, err)
		}
	}
	for _, kept := range []string{keepHandle.Dir, unrelatedDir} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s preserved, stat err=%v", kept, err)
		}
	}
	if _, err := os.Lstat(symlinkDir); err != nil {
		t.Fatalf("expected symlink %s preserved, lstat err=%v", symlinkDir, err)
	}
}
