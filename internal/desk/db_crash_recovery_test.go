package desk

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCleanupStalePostgresLocksCases(t *testing.T) {
	origAlive := pgProcessAliveFn
	origCmd := pgProcessCommandFn
	t.Cleanup(func() {
		pgProcessAliveFn = origAlive
		pgProcessCommandFn = origCmd
	})

	makeCluster := func(t *testing.T, pidContent string) (pgData, socketDir, pidPath, lockPath string) {
		t.Helper()
		root := t.TempDir()
		pgData = filepath.Join(root, "postgres")
		if err := os.MkdirAll(pgData, 0700); err != nil {
			t.Fatal(err)
		}
		pidPath = filepath.Join(pgData, "postmaster.pid")
		if err := os.WriteFile(pidPath, []byte(pidContent), 0600); err != nil {
			t.Fatal(err)
		}
		lockPath = filepath.Join(root, ".s.PGSQL.5432.lock")
		if err := os.WriteFile(lockPath, []byte("5432\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return pgData, root, pidPath, lockPath
	}

	t.Run("dead PID removes stale postmaster.pid and socket lock", func(t *testing.T) {
		pgData, root, pidPath, lockPath := makeCluster(t, "424242\n/tmp/pg\n1700000000\n5432\n")
		pgProcessAliveFn = func(pid int) error { return syscall.ESRCH }
		pgProcessCommandFn = func(pid int) (string, string, error) {
			t.Fatal("process command must not be inspected when kill(0) returns ESRCH")
			return "", "", nil
		}

		cleaned, err := cleanupStalePostgresLocks(pgData, root)
		if err != nil {
			t.Fatalf("cleanupStalePostgresLocks: %v", err)
		}
		if !cleaned {
			t.Fatal("expected stale lock cleanup for dead PID")
		}
		if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
			t.Fatalf("expected postmaster.pid removed, stat err=%v", err)
		}
		if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
			t.Fatalf("expected .s.PGSQL.5432.lock removed, stat err=%v", err)
		}
	})

	t.Run("recycled non-postgres PID removes stale postmaster.pid and socket lock", func(t *testing.T) {
		pgData, root, pidPath, lockPath := makeCluster(t, "12345\n"+t.TempDir()+"\n1700000000\n5432\n")
		pgProcessAliveFn = func(pid int) error { return nil }
		pgProcessCommandFn = func(pid int) (string, string, error) {
			return "python3", "/usr/bin/python3 -m http.server", nil
		}

		cleaned, err := cleanupStalePostgresLocks(pgData, root)
		if err != nil {
			t.Fatalf("cleanupStalePostgresLocks: %v", err)
		}
		if !cleaned {
			t.Fatal("expected stale lock cleanup for recycled non-postgres PID")
		}
		if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
			t.Fatalf("expected postmaster.pid removed, stat err=%v", err)
		}
		if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
			t.Fatalf("expected .s.PGSQL.5432.lock removed, stat err=%v", err)
		}
	})

	t.Run("recycled postgres PID for another data dir removes stale postmaster.pid", func(t *testing.T) {
		pgData, root, pidPath, lockPath := makeCluster(t, "23456\n/old/pg\n1700000000\n5432\n")
		pgProcessAliveFn = func(pid int) error { return nil }
		pgProcessCommandFn = func(pid int) (string, string, error) {
			return "postgres", "/opt/pg17/bin/postgres -D /some/other/cluster/postgres", nil
		}

		cleaned, err := cleanupStalePostgresLocks(pgData, root)
		if err != nil {
			t.Fatalf("cleanupStalePostgresLocks: %v", err)
		}
		if !cleaned {
			t.Fatal("expected stale lock cleanup for postgres running on a different data dir")
		}
		if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
			t.Fatalf("expected postmaster.pid removed, stat err=%v", err)
		}
		if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
			t.Fatalf("expected .s.PGSQL.5432.lock removed, stat err=%v", err)
		}
	})

	t.Run("live postgres PID on same data dir is never removed", func(t *testing.T) {
		pgData, root, pidPath, lockPath := makeCluster(t, "34567\n")
		pgProcessAliveFn = func(pid int) error { return nil }
		pgProcessCommandFn = func(pid int) (string, string, error) {
			return "postgres", fmt.Sprintf("/opt/pg17/bin/postgres -D %s", pgData), nil
		}

		cleaned, err := cleanupStalePostgresLocks(pgData, root)
		if err != nil {
			t.Fatalf("cleanupStalePostgresLocks: %v", err)
		}
		if cleaned {
			t.Fatal("must not clean postmaster.pid for live postgres on same data dir")
		}
		if _, err := os.Stat(pidPath); err != nil {
			t.Fatalf("expected postmaster.pid preserved, stat err=%v", err)
		}
		if _, err := os.Stat(lockPath); err != nil {
			t.Fatalf("expected .s.PGSQL.5432.lock preserved, stat err=%v", err)
		}
	})
}

func TestSyncPostgresSocketDirAtomicRename(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "postgresql.conf")
	initial := "listen_addresses = ''\nunix_socket_directories = '/old/.vernier'\n"
	if err := os.WriteFile(conf, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(conf)
	if err != nil {
		t.Fatal(err)
	}
	beforeStat, ok := beforeInfo.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("expected unix Stat_t")
	}

	if err := syncPostgresSocketDir(conf, "/new/.vernier"); err != nil {
		t.Fatalf("syncPostgresSocketDir: %v", err)
	}

	afterInfo, err := os.Stat(conf)
	if err != nil {
		t.Fatal(err)
	}
	if afterInfo.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 perms, got %o", afterInfo.Mode().Perm())
	}
	afterStat, ok := afterInfo.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("expected unix Stat_t")
	}
	if beforeStat.Ino == afterStat.Ino {
		t.Fatalf("expected atomic rename to replace inode, before=%d after=%d", beforeStat.Ino, afterStat.Ino)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Fatalf("unexpected leftover temp file: %s", entry.Name())
		}
	}
}

func TestEnsurePostgresRunningCrashRecoveryOnLocalPG17(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_AUTO_BACKUP", "0")

	dataDir, err := os.MkdirTemp("/tmp", "ctx-crash-pg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	if err := os.Chmod(dataDir, 0700); err != nil {
		t.Fatal(err)
	}

	// Initialize cluster cleanly, then stop it.
	app, err := Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("initial Open failed: %v", err)
	}
	app.Close()

	pgData := filepath.Join(dataDir, "postgres")
	pidPath := filepath.Join(pgData, "postmaster.pid")
	sockLockPath := filepath.Join(dataDir, ".s.PGSQL.5432.lock")

	// 1. Simulate sudden power loss with a dead PID in postmaster.pid + stale socket lock.
	deadPIDContent := fmt.Sprintf("99999999\n%s\n1700000000\n5432\n%s\n*\n5432001 12345\nready   \n", pgData, dataDir)
	if err := os.WriteFile(pidPath, []byte(deadPIDContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sockLockPath, []byte("99999999\n"+pgData+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	app2, err := Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open after dead postmaster.pid failed: %v", err)
	}
	app2.Close()

	// 2. Simulate OS reboot PID recycling: postmaster.pid holds current Go test PID (alive, non-postgres).
	recycledPIDContent := fmt.Sprintf("%d\n%s\n1700000000\n5432\n%s\n*\n5432001 12345\nready   \n", os.Getpid(), pgData, dataDir)
	if err := os.WriteFile(pidPath, []byte(recycledPIDContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sockLockPath, []byte(fmt.Sprintf("%d\n%s\n", os.Getpid(), pgData)), 0600); err != nil {
		t.Fatal(err)
	}

	app3, err := Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open after recycled non-postgres postmaster.pid failed: %v", err)
	}
	t.Cleanup(app3.Close)

	var one int
	if err := app3.db.QueryRow(t.Context(), "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("expected healthy PG17 after crash recovery, got one=%d err=%v", one, err)
	}
}

func TestCleanOrphanedWorktreeIndexLocks(t *testing.T) {
	origCheck := gitActiveProcessCheckFn
	t.Cleanup(func() { gitActiveProcessCheckFn = origCheck })

	repo := t.TempDir()
	startTime := time.Now().Add(-10 * time.Second)
	oldTime := startTime.Add(-2 * time.Minute)
	newTime := startTime.Add(5 * time.Second)

	setupWT := func(entryName, wtRelDir string, mtime time.Time) string {
		t.Helper()
		wtAdmin := filepath.Join(repo, ".git", "worktrees", entryName)
		wtPath := filepath.Join(repo, wtRelDir)
		if err := os.MkdirAll(wtAdmin, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(wtPath, 0755); err != nil {
			t.Fatal(err)
		}
		gitdirContent := filepath.Join(wtPath, ".git") + "\n"
		if err := os.WriteFile(filepath.Join(wtAdmin, "gitdir"), []byte(gitdirContent), 0644); err != nil {
			t.Fatal(err)
		}
		lockPath := filepath.Join(wtAdmin, "index.lock")
		if err := os.WriteFile(lockPath, []byte{}, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(lockPath, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return lockPath
	}

	orphanLock := setupWT("coord-vrn-1-r1", filepath.Join(".worktrees", "coord-vrn-1-r1"), oldTime)
	activeGitLock := setupWT("coord-vrn-2-r1", filepath.Join(".worktrees", "coord-vrn-2-r1"), oldTime)
	freshLock := setupWT("coord-vrn-3-r1", filepath.Join(".worktrees", "coord-vrn-3-r1"), newTime)
	runnerLock := setupWT("runner-vrn-4-r1", filepath.Join(".worktrees", "runner-vrn-4-r1"), oldTime)
	userLock := setupWT("user-feature", filepath.Join("..", "user-feature"), oldTime)

	gitActiveProcessCheckFn = func(wtPath, lockPath, entryName string) bool {
		return entryName == "coord-vrn-2-r1"
	}

	removed, err := cleanOrphanedWorktreeIndexLocks([]string{repo}, startTime)
	if err != nil {
		t.Fatalf("cleanOrphanedWorktreeIndexLocks: %v", err)
	}
	if len(removed) != 1 || removed[0] != orphanLock {
		t.Fatalf("expected only %s removed, got %v", orphanLock, removed)
	}

	if _, err := os.Stat(orphanLock); !os.IsNotExist(err) {
		t.Fatalf("expected orphaned coordinator lock removed, stat err=%v", err)
	}
	for name, path := range map[string]string{
		"active git lock": activeGitLock,
		"fresh lock":      freshLock,
		"runner lock":     runnerLock,
		"user lock":       userLock,
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %s (%s) preserved, stat err=%v", name, path, err)
		}
	}
}
