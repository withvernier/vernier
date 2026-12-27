package pgops_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/pgops"
	"vernier/internal/runtimeconfig"
)

func TestRuntimeBackupAndLaunch(t *testing.T) {
	b := runtimeconfig.Backup{Interval: 11 * time.Hour, Keep: 3, Timeout: 7 * time.Minute}
	root := t.TempDir()
	cfg := pgops.ScheduleForRoot(root, b)
	if cfg.BackupsDir != filepath.Join(root, "backups") || cfg.Interval != b.Interval || cfg.Keep != 3 || cfg.RunTimeout != b.Timeout {
		t.Fatal(cfg)
	}
	launch := t.TempDir()
	if err := os.Chmod(launch, 0700); err != nil {
		t.Fatal(err)
	}
	if err := pgops.PublishMigrationTimeout(launch, 17*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := pgops.PublishMigrationTimeout(launch, time.Minute); err == nil {
		t.Fatal("overwritten marker")
	}
	data, err := os.ReadFile(filepath.Join(launch, "migration-idle-ms"))
	if err != nil || string(data) != "1020000" {
		t.Fatal(string(data), err)
	}
}

func TestRuntimeBackupExternalIsolation(t *testing.T) {
	root := t.TempDir()
	b := runtimeconfig.Defaults().Backup
	b.Directory = filepath.Join(root, "disk")
	a := pgops.ScheduleForRoot("a", b)
	other := pgops.ScheduleForRoot("b", b)
	if a.BackupsDir == other.BackupsDir || a.CheckTarget() == nil {
		t.Fatal("missing external disk")
	}
	if err := os.Mkdir(b.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := other.CheckTarget(); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other.BackupsDir, a.BackupsDir); err != nil {
		t.Fatal(err)
	}
	if err := a.CheckTarget(); err == nil {
		t.Fatal("followed symlink")
	}
	a.CreateFunc = func(context.Context, BackupCreateOptions) (BackupCreateResult, error) {
		t.Fatal("created")
		return BackupCreateResult{}, nil
	}
	a.PruneFunc = func(context.Context, string, int) (BackupPruneResult, error) {
		t.Fatal("pruned")
		return BackupPruneResult{}, nil
	}
	scheduler := pgops.NewBackupScheduler(a)
	defer scheduler.Stop()
	scheduler.RunOnce()
}

func TestRuntimeConfSyncMaxConnections(t *testing.T) {
	const wantLine = "max_connections = 80"
	if pgops.DefaultLocalPGMaxConnections != 80 {
		t.Fatalf("DefaultLocalPGMaxConnections = %d, want 80", pgops.DefaultLocalPGMaxConnections)
	}
	for _, goos := range []string{"linux", "darwin"} {
		extra := pgops.InitExtraConf("/tmp/vrn-data", goos)
		if !strings.Contains(extra, wantLine+"\n") {
			t.Fatalf("InitExtraConf(%q) missing %q:\n%s", goos, wantLine, extra)
		}
		if strings.Contains(extra, "max_connections = 14") || strings.Contains(extra, "max_connections = 40") {
			t.Fatalf("InitExtraConf(%q) kept stale max_connections:\n%s", goos, extra)
		}
	}

	dir := t.TempDir()
	conf := filepath.Join(dir, "postgresql.conf")

	// Appends max_connections = 80 when absent.
	if err := os.WriteFile(conf, []byte("listen_addresses = ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := pgops.SyncRuntimeConf(conf, "/tmp/vrn-data", "linux", pgops.WriteFileDurable); err != nil {
		t.Fatalf("SyncRuntimeConf append failed: %v", err)
	}
	got, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), wantLine) {
		t.Fatalf("expected %q to be appended, got:\n%s", wantLine, got)
	}

	// Upgrades stale max_connections = 40 and aligns initdb default line.
	stale := "max_connections = 100\t\t\t# (change requires restart)\nlisten_addresses = ''\nunix_socket_directories = '/tmp/vrn-data'\nmax_connections = 40\nmax_locks_per_transaction = 256\nfsync = on\nfull_page_writes = on\n"
	if err := os.WriteFile(conf, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}
	if err := pgops.SyncRuntimeConf(conf, "/tmp/vrn-data", "linux", pgops.WriteFileDurable); err != nil {
		t.Fatalf("SyncRuntimeConf update failed: %v", err)
	}
	got, err = os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), wantLine) || strings.Contains(string(got), "max_connections = 40") || strings.Contains(string(got), "max_connections = 100") {
		t.Fatalf("expected stale max_connections to be updated to %q, got:\n%s", wantLine, got)
	}

	// Idempotent no-op when already aligned.
	writes := 0
	countingWrite := func(path string, data []byte, perm os.FileMode) error {
		writes++
		return pgops.WriteFileDurable(path, data, perm)
	}
	if err := pgops.SyncRuntimeConf(conf, "/tmp/vrn-data", "linux", countingWrite); err != nil {
		t.Fatalf("SyncRuntimeConf idempotent call failed: %v", err)
	}
	if writes != 0 {
		t.Fatalf("expected idempotent SyncRuntimeConf to perform 0 writes, got %d", writes)
	}
}
