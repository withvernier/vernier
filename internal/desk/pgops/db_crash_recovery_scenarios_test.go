package pgops_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/pgops"
)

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
	origCheck := pgops.GitActiveProcessCheckFn
	t.Cleanup(func() { pgops.GitActiveProcessCheckFn = origCheck })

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

	pgops.GitActiveProcessCheckFn = func(wtPath, lockPath, entryName string) bool {
		return entryName == "coord-vrn-2-r1"
	}

	removed, err := pgops.CleanOrphanedWorktreeIndexLocks([]string{repo}, startTime)
	if err != nil {
		t.Fatalf("pgops.CleanOrphanedWorktreeIndexLocks: %v", err)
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

func TestPGOpenDemoWithoutPGCtlInPathPreservesSystemPG17(t *testing.T) {
	requireDeskPostgres(t)
	// Locate real PostgreSQL 17 before stripping PATH so we can also verify
	// fallback on hosts with non-standard PG17 install directories.
	origRes, err := pgops.ResolveLocal(t.Context())
	if err != nil {
		t.Fatalf("resolve host PostgreSQL 17: %v", err)
	}
	realBin := origRes.BinDir
	if sharedPG != nil {
		realBin = sharedPG.BinDir()
	}

	// Expose only git. On Linux /bin may also expose pg_config via /usr/bin.
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git unavailable: %v", err)
	}
	cleanPathDir := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(cleanPathDir, "git")); err != nil {
		t.Fatalf("symlink git: %v", err)
	}
	t.Setenv("PATH", cleanPathDir)
	t.Setenv("VRN_PG_BIN", "")
	t.Setenv("VRN_PG_NO_DOWNLOAD", "1")

	for _, tool := range []string{"pg_config", "pg_ctl", "initdb"} {
		if p, lookErr := exec.LookPath(tool); lookErr == nil {
			t.Fatalf("expected %s to be absent from clean PATH, found %s", tool, p)
		}
	}

	// Strict system mode rejects missing pg_ctl in PATH.
	t.Setenv("VRN_PG_MODE", "system")
	if _, openErr := Open(t.Context(), filepath.Join(t.TempDir(), "sys-fail"), "", "main"); openErr == nil || !strings.Contains(openErr.Error(), "VRN_PG_MODE=system") {
		t.Fatalf("expected missing system PostgreSQL error, got %v", openErr)
	}

	// Only installations in the resolver's search list can be discovered without PATH.
	t.Setenv("VRN_PG_MODE", "auto")
	if !slices.Contains(pgops.DefaultBinDirs(), realBin) {
		t.Setenv("VRN_PG_BIN", realBin)
	}
	dataDir, err := os.MkdirTemp("/tmp", "vrn-demo-zeroconfig-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	if err := os.Chmod(dataDir, 0700); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	app, err := Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open demo without pg_ctl in PATH failed: %v", err)
	}
	defer app.Close()
	if app.pg.Source == "path" {
		t.Fatalf("expected non-path PG resolution without pg_ctl in PATH, got %q", app.pg.Source)
	}
}
