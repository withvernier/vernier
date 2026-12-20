package pgops_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/desk/pgops"
	"vernier/internal/runtimeconfig"
)

func writeFakeValidBackup(t *testing.T, backupsRoot, name string, createdAt time.Time) BackupCreateResult {
	t.Helper()
	dir := filepath.Join(backupsRoot, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	dumpBytes := []byte(fmt.Sprintf("-- backup %s at %s\n", name, createdAt.Format(time.RFC3339Nano)))
	dumpPath := filepath.Join(dir, BackupDumpFile)
	if err := pgops.WriteFileAtomicDurable(dumpPath, dumpBytes, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(dumpBytes)
	manifest := BackupManifest{
		Version:       BackupManifestVersion,
		CreatedAt:     createdAt.UTC().Format(time.RFC3339Nano),
		SchemaVersion: SupportedSchemaVersion,
		DumpFile:      BackupDumpFile,
		SHA256:        hex.EncodeToString(sum[:]),
		SizeBytes:     int64(len(dumpBytes)),
		SanitizedDSN:  "host=/tmp/test port=5432 user=ctx_local dbname=postgres sslmode=disable",
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgops.WriteFileAtomicDurable(filepath.Join(dir, BackupManifestFile), append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	return BackupCreateResult{Dir: dir, Manifest: manifest}
}

func TestBackupSchedulerInitialWaitDuration(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	t.Run("no backups triggers immediately", func(t *testing.T) {
		sched := pgops.NewBackupScheduler(BackupScheduleConfig{
			DataDir:    t.TempDir(),
			BackupsDir: filepath.Join(t.TempDir(), "backups"),
			Interval:   6 * time.Hour,
			Keep:       5,
			Now:        func() time.Time { return now },
		})
		if got := sched.InitialWaitDuration(); got != 0 {
			t.Fatalf("expected 0 wait when no backups exist, got %v", got)
		}
	})

	t.Run("stale backup older than 6h triggers immediately", func(t *testing.T) {
		backupsDir := filepath.Join(t.TempDir(), "backups")
		writeFakeValidBackup(t, backupsDir, "backup-stale", now.Add(-7*time.Hour))

		sched := pgops.NewBackupScheduler(BackupScheduleConfig{
			DataDir:    t.TempDir(),
			BackupsDir: backupsDir,
			Interval:   6 * time.Hour,
			Keep:       5,
			Now:        func() time.Time { return now },
		})
		if got := sched.InitialWaitDuration(); got != 0 {
			t.Fatalf("expected 0 wait after >6h idle, got %v", got)
		}
	})

	t.Run("recent backup waits remaining interval", func(t *testing.T) {
		backupsDir := filepath.Join(t.TempDir(), "backups")
		writeFakeValidBackup(t, backupsDir, "backup-recent", now.Add(-2*time.Hour))

		sched := pgops.NewBackupScheduler(BackupScheduleConfig{
			DataDir:    t.TempDir(),
			BackupsDir: backupsDir,
			Interval:   6 * time.Hour,
			Keep:       5,
			Now:        func() time.Time { return now },
		})
		if got := sched.InitialWaitDuration(); got != 4*time.Hour {
			t.Fatalf("expected 4h remaining wait, got %v", got)
		}
	})
}

func TestBackupSchedulerRollingRotation(t *testing.T) {
	backupsDir := filepath.Join(t.TempDir(), "backups")
	baseTime := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)

	var seq atomic.Int64
	doneCh := make(chan struct{}, 1)

	sched := pgops.NewBackupScheduler(BackupScheduleConfig{
		DataDir:      t.TempDir(),
		BackupsDir:   backupsDir,
		Interval:     15 * time.Millisecond,
		Keep:         5,
		InitialDelay: 0,
		CreateFunc: func(ctx context.Context, opts BackupCreateOptions) (BackupCreateResult, error) {
			n := seq.Add(1)
			ts := baseTime.Add(time.Duration(n) * time.Minute)
			return writeFakeValidBackup(t, opts.OutDir, fmt.Sprintf("backup-%03d", n), ts), nil
		},
		PruneFunc: func(ctx context.Context, backupsRoot string, keep int) (BackupPruneResult, error) {
			res, err := BackupPrune(ctx, backupsRoot, keep)
			if err == nil && seq.Load() >= 7 {
				select {
				case doneCh <- struct{}{}:
				default:
				}
			}
			return res, err
		},
	})

	sched.Start()
	select {
	case <-doneCh:
	case <-time.After(15 * time.Second):
		sched.Stop()
		t.Fatalf("timed out waiting for 7 scheduled backups (got %d)", seq.Load())
	}
	sched.Stop()

	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		t.Fatalf("readdir backupsDir: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("expected exactly 5 rotated backups kept, got %d", len(entries))
	}
	for _, entry := range entries {
		if _, err := BackupVerify(t.Context(), filepath.Join(backupsDir, entry.Name())); err != nil {
			t.Fatalf("kept backup %s failed verification: %v", entry.Name(), err)
		}
	}
	// Verify oldest backups were pruned.
	if _, err := os.Stat(filepath.Join(backupsDir, "backup-001")); !os.IsNotExist(err) {
		t.Fatalf("expected oldest backup-001 pruned, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(backupsDir, "backup-002")); !os.IsNotExist(err) {
		t.Fatalf("expected backup-002 pruned, stat err=%v", err)
	}
}

func TestBackupSchedulerOnLocalPG17(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_AUTO_BACKUP", "0")

	dataDir, err := os.MkdirTemp("/tmp", "ctx-bksch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	if err := os.Chmod(dataDir, 0700); err != nil {
		t.Fatal(err)
	}

	app, err := Open(t.Context(), dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open local PG17 failed: %v", err)
	}
	t.Cleanup(app.Close)

	backupsDir := filepath.Join(dataDir, "backups")
	sched := pgops.NewBackupScheduler(BackupScheduleConfig{
		DataDir:      dataDir,
		BackupsDir:   backupsDir,
		Interval:     6 * time.Hour,
		Keep:         5,
		InitialDelay: 0,
	})
	sched.RunOnce()

	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		t.Fatalf("readdir backupsDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 backup created on PG17, got %d", len(entries))
	}
	if _, err := BackupVerify(t.Context(), filepath.Join(backupsDir, entries[0].Name())); err != nil {
		t.Fatalf("BackupVerify failed: %v", err)
	}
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
