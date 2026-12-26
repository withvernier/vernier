package desktest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestReapOrphanedClusters(t *testing.T) {
	tmpRoot := t.TempDir()

	// Create a guaranteed-dead PID via a short-lived exited subprocess.
	shortCmd := exec.Command("true")
	if err := shortCmd.Run(); err != nil {
		t.Fatalf("run short subprocess: %v", err)
	}
	deadPID := shortCmd.Process.Pid

	// (a) Dead owner.pid directory -> must be reaped and removed.
	deadDir := filepath.Join(tmpRoot, ClusterPrefix+"dead-owner")
	if err := os.MkdirAll(filepath.Join(deadDir, "postgres"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deadDir, "owner.pid"), []byte(strconv.Itoa(deadPID)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deadDir, "postgres.pid"), []byte("99999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// (a2) Dead owner with a live child process recorded in postgres.pid -> child killed and dir removed.
	liveOrphanDir := filepath.Join(tmpRoot, ClusterPrefix+"dead-owner-live-child")
	if err := os.MkdirAll(liveOrphanDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(liveOrphanDir, "owner.pid"), []byte(strconv.Itoa(deadPID)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatalf("start child sleep: %v", err)
	}
	childDone := make(chan error, 1)
	go func() { childDone <- child.Wait() }()
	t.Cleanup(func() {
		_ = child.Process.Kill()
		<-childDone
	})
	if err := os.WriteFile(filepath.Join(liveOrphanDir, "postgres.pid"), []byte(strconv.Itoa(child.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// (a3) Missing owner.pid and older than 10m -> must be reaped.
	staleNoOwner := filepath.Join(tmpRoot, ClusterPrefix+"stale-no-owner")
	if err := os.MkdirAll(staleNoOwner, 0o700); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-15 * time.Minute)
	if err := os.Chtimes(staleNoOwner, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	// (a4) Missing owner.pid but fresh (<10m) -> must be preserved.
	freshNoOwner := filepath.Join(tmpRoot, ClusterPrefix+"fresh-no-owner")
	if err := os.MkdirAll(freshNoOwner, 0o700); err != nil {
		t.Fatal(err)
	}

	// (b) Current process as owner.pid -> must be preserved untouched.
	liveDir := filepath.Join(tmpRoot, ClusterPrefix+"live-owner")
	if err := os.MkdirAll(liveDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(liveDir, "owner.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	liveMarker := filepath.Join(liveDir, "keep.txt")
	if err := os.WriteFile(liveMarker, []byte("alive"), 0o600); err != nil {
		t.Fatal(err)
	}

	// (c) Unrelated dir and symlink -> must never be touched.
	unrelatedDir := filepath.Join(tmpRoot, "other-temp-dir")
	if err := os.MkdirAll(unrelatedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symlinkDir := filepath.Join(tmpRoot, ClusterPrefix+"symlink")
	if err := os.Symlink(unrelatedDir, symlinkDir); err != nil {
		t.Fatal(err)
	}

	reaped := ReapOrphanedClusters(tmpRoot)
	if reaped != 3 {
		t.Fatalf("ReapOrphanedClusters() = %d, want 3", reaped)
	}

	for _, removed := range []string{deadDir, liveOrphanDir, staleNoOwner} {
		if _, err := os.Stat(removed); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be reaped, stat err=%v", removed, err)
		}
	}
	if err := syscall.Kill(child.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
		// Reap exit status if child is zombie waiting on Wait() goroutine.
		select {
		case <-childDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("expected orphan child pid %d to be terminated, kill err=%v", child.Process.Pid, err)
		}
	}

	for _, kept := range []string{liveDir, liveMarker, freshNoOwner, unrelatedDir} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to be preserved, stat err=%v", kept, err)
		}
	}
	if _, err := os.Lstat(symlinkDir); err != nil {
		t.Fatalf("expected symlink %s to be preserved, lstat err=%v", symlinkDir, err)
	}
}
