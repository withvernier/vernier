package pgops

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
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
