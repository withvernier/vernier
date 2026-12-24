package pgops_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"vernier/internal/desk/pgops"
)

// syncPostgresSocketDir keeps unix_socket_directories aligned with the active data root.
func syncPostgresSocketDir(confPath, root string) error {
	return pgops.SyncRuntimeConf(confPath, root, runtime.GOOS, pgops.WriteFileDurable)
}

func TestSyncPostgresSocketDir(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "postgresql.conf")

	initial := "listen_addresses = ''\nunix_socket_directories = '/old/.ctx-next'\nmax_connections = 14\n"
	if err := os.WriteFile(conf, []byte(initial), 0600); err != nil {
		t.Fatalf("write initial conf: %v", err)
	}

	if err := syncPostgresSocketDir(conf, "/new/.vernier"); err != nil {
		t.Fatalf("syncPostgresSocketDir update failed: %v", err)
	}
	got, err := os.ReadFile(conf)
	if err != nil {
		t.Fatalf("read updated conf: %v", err)
	}
	if !strings.Contains(string(got), "unix_socket_directories = '/new/.vernier'") {
		t.Fatalf("expected updated socket dir, got:\n%s", got)
	}
	if strings.Contains(string(got), ".ctx-next") {
		t.Fatalf("stale socket dir must be replaced, got:\n%s", got)
	}

	// Idempotent no-op on second call.
	if err := syncPostgresSocketDir(conf, "/new/.vernier"); err != nil {
		t.Fatalf("syncPostgresSocketDir idempotent call failed: %v", err)
	}

	// Appends line if missing.
	if err := os.WriteFile(conf, []byte("listen_addresses = ''\n"), 0600); err != nil {
		t.Fatalf("write minimal conf: %v", err)
	}
	if err := syncPostgresSocketDir(conf, "/tmp/vrn-data"); err != nil {
		t.Fatalf("syncPostgresSocketDir append failed: %v", err)
	}
	got, _ = os.ReadFile(conf)
	if !strings.Contains(string(got), "unix_socket_directories = '/tmp/vrn-data'") {
		t.Fatalf("expected appended socket dir, got:\n%s", got)
	}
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

func TestInitExtraConfAndSyncRuntimeConfMaxLocks(t *testing.T) {
	const wantLine = "max_locks_per_transaction = 256"
	for _, goos := range []string{"linux", "darwin"} {
		extra := pgops.InitExtraConf("/tmp/vrn-data", goos)
		if !strings.Contains(extra, wantLine+"\n") {
			t.Fatalf("InitExtraConf(%q) missing %q:\n%s", goos, wantLine, extra)
		}
	}

	dir := t.TempDir()
	conf := filepath.Join(dir, "postgresql.conf")

	// Appends max_locks_per_transaction when absent.
	if err := os.WriteFile(conf, []byte("listen_addresses = ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncPostgresSocketDir(conf, "/tmp/vrn-data"); err != nil {
		t.Fatalf("SyncRuntimeConf append failed: %v", err)
	}
	got, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), wantLine) {
		t.Fatalf("expected %q to be appended, got:\n%s", wantLine, got)
	}

	// Updates stale max_locks_per_transaction value.
	stale := "listen_addresses = ''\nunix_socket_directories = '/tmp/vrn-data'\nmax_locks_per_transaction = 64\nfsync = on\nfull_page_writes = on\n"
	if err := os.WriteFile(conf, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncPostgresSocketDir(conf, "/tmp/vrn-data"); err != nil {
		t.Fatalf("SyncRuntimeConf update failed: %v", err)
	}
	got, err = os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), wantLine) || strings.Contains(string(got), "max_locks_per_transaction = 64") {
		t.Fatalf("expected stale max_locks_per_transaction to be updated, got:\n%s", got)
	}

	// Idempotent no-op when already aligned.
	beforeInfo, err := os.Stat(conf)
	if err != nil {
		t.Fatal(err)
	}
	if err := syncPostgresSocketDir(conf, "/tmp/vrn-data"); err != nil {
		t.Fatalf("SyncRuntimeConf idempotent call failed: %v", err)
	}
	afterInfo, err := os.Stat(conf)
	if err != nil {
		t.Fatal(err)
	}
	beforeStat, ok1 := beforeInfo.Sys().(*syscall.Stat_t)
	afterStat, ok2 := afterInfo.Sys().(*syscall.Stat_t)
	if ok1 && ok2 && beforeStat.Ino != afterStat.Ino {
		t.Fatalf("expected idempotent SyncRuntimeConf not to rewrite file (ino %d -> %d)", beforeStat.Ino, afterStat.Ino)
	}
}
