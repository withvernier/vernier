package desk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
	"vernier/internal/runtimeconfig"
)

func TestRuntimeBackupAndLaunch(t *testing.T) {
	b := runtimeconfig.Backup{Interval: 11 * time.Hour, Keep: 3, Timeout: 7 * time.Minute}
	root := t.TempDir()
	cfg := scheduleForRoot(root, b)
	if cfg.BackupsDir != filepath.Join(root, "backups") || cfg.Interval != b.Interval || cfg.Keep != 3 || cfg.RunTimeout != b.Timeout {
		t.Fatal(cfg)
	}
	launch := t.TempDir()
	if err := os.Chmod(launch, 0700); err != nil {
		t.Fatal(err)
	}
	if err := publishMigrationTimeout(launch, 17*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := publishMigrationTimeout(launch, time.Minute); err == nil {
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
	a := scheduleForRoot("a", b)
	other := scheduleForRoot("b", b)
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
	scheduler := newBackupScheduler(a)
	defer scheduler.Stop()
	scheduler.runOnce()
}

func TestRuntimeBackupInspection(t *testing.T) {
	t.Setenv("VRN_AUTO_BACKUP", "1")
	root := t.TempDir()
	b := runtimeconfig.Defaults().Backup
	b.Keep = 1
	dir := filepath.Join(root, "backups")
	for i, name := range []string{"backup-old", "backup-new"} {
		writeFakeValidBackup(t, dir, name, time.Now().Add(-time.Duration(16-i)*time.Hour))
	}
	writeFakeValidBackup(t, filepath.Join(dir, "pre-migration"), "backup-snapshot", time.Now())
	for range 2 {
		s, err := InspectBackups(t.Context(), root, b)
		if err != nil || !s.Overdue || s.Valid != 2 || s.Excess != 1 || len(s.Migration) != 1 {
			t.Fatal(s, err)
		}
	}
}
