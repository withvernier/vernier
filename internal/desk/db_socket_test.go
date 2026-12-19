package desk

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"vernier/internal/desk/pgops"
)

// syncPostgresSocketDir keeps unix_socket_directories aligned with the active data root.
func syncPostgresSocketDir(confPath, root string) error {
	return pgops.SyncRuntimeConf(confPath, root, runtime.GOOS, WriteFileDurable)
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
