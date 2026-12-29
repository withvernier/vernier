package pgops_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/pgops"
)

func TestPreMigrationRetentionPrunesOldSnapshotsKeepsNewestAndRegularBackups(t *testing.T) {
	root := t.TempDir()
	regularDir := filepath.Join(root, "backups")
	preMigDir := pgops.PreMigrationBackupsDir(root)
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	// Regular backups in backups/ must never be touched.
	writeFakeValidBackup(t, regularDir, "backup-regular-001", base.Add(-48*time.Hour))
	writeFakeValidBackup(t, regularDir, "backup-regular-002", base.Add(-24*time.Hour))

	// Six valid pre-migration snapshots.
	for i := 1; i <= 6; i++ {
		writeFakeValidBackup(t, preMigDir, fmt.Sprintf("backup-20261220T10000%dZ", i), base.Add(time.Duration(i)*time.Minute))
	}

	// Hidden in-progress and non-backup directories inside pre-migration must be ignored.
	pendingDir := filepath.Join(preMigDir, ".pending-12345")
	if err := os.MkdirAll(pendingDir, 0700); err != nil {
		t.Fatal(err)
	}
	corruptDir := filepath.Join(preMigDir, "backup-corrupt")
	if err := os.MkdirAll(corruptDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corruptDir, "manifest.json"), []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}

	res, err := pgops.PrunePreMigrationBackups(t.Context(), root, pgops.PreMigrationRetentionOptions{})
	if err != nil {
		t.Fatalf("PrunePreMigrationBackups failed: %v", err)
	}
	if res.Keep != pgops.DefaultPreMigrationBackupKeep {
		t.Fatalf("expected default keep=%d, got %d", pgops.DefaultPreMigrationBackupKeep, res.Keep)
	}
	wantKept := []string{
		"backup-20261220T100006Z",
		"backup-20261220T100005Z",
		"backup-20261220T100004Z",
	}
	if !slices.Equal(res.Kept, wantKept) {
		t.Fatalf("kept = %v, want %v", res.Kept, wantKept)
	}
	wantRemoved := []string{
		"backup-20261220T100003Z",
		"backup-20261220T100002Z",
		"backup-20261220T100001Z",
	}
	if !slices.Equal(res.Removed, wantRemoved) {
		t.Fatalf("removed = %v, want %v", res.Removed, wantRemoved)
	}
	if res.FreedBytes <= 0 {
		t.Fatalf("expected positive FreedBytes, got %d", res.FreedBytes)
	}

	for _, name := range wantKept {
		if _, err := BackupVerify(t.Context(), filepath.Join(preMigDir, name)); err != nil {
			t.Fatalf("kept snapshot %s failed verification: %v", name, err)
		}
	}
	for _, name := range wantRemoved {
		if _, err := os.Stat(filepath.Join(preMigDir, name)); !os.IsNotExist(err) {
			t.Fatalf("expected removed snapshot %s to be deleted, stat err=%v", name, err)
		}
	}
	// Control case: regular backups are never deleted.
	for _, name := range []string{"backup-regular-001", "backup-regular-002"} {
		if _, err := BackupVerify(t.Context(), filepath.Join(regularDir, name)); err != nil {
			t.Fatalf("regular backup %s must remain intact: %v", name, err)
		}
	}
	if _, err := os.Stat(pendingDir); err != nil {
		t.Fatalf("pending dir must remain untouched: %v", err)
	}
	if _, err := os.Stat(corruptDir); err != nil {
		t.Fatalf("unverified dir must remain untouched: %v", err)
	}
}

func TestPreMigrationRetentionNeverDeletesLatestOrProtected(t *testing.T) {
	t.Run("missing directory is a safe no-op", func(t *testing.T) {
		res, err := pgops.PrunePreMigrationBackups(t.Context(), t.TempDir(), pgops.PreMigrationRetentionOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Kept) != 0 || len(res.Removed) != 0 || res.FreedBytes != 0 {
			t.Fatalf("expected empty result, got %+v", res)
		}
	})

	t.Run("negative keep rejected", func(t *testing.T) {
		if _, err := pgops.PrunePreMigrationBackups(t.Context(), t.TempDir(), pgops.PreMigrationRetentionOptions{Keep: -1}); err == nil {
			t.Fatal("expected error for negative keep")
		}
	})

	t.Run("single latest snapshot is never deleted", func(t *testing.T) {
		root := t.TempDir()
		preMigDir := pgops.PreMigrationBackupsDir(root)
		writeFakeValidBackup(t, preMigDir, "backup-only", time.Now().UTC())

		res, err := pgops.PrunePreMigrationBackups(t.Context(), root, pgops.PreMigrationRetentionOptions{Keep: 1})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(res.Kept, []string{"backup-only"}) || len(res.Removed) != 0 || res.FreedBytes != 0 {
			t.Fatalf("latest snapshot must be kept untouched, got %+v", res)
		}
	})

	t.Run("protected snapshot survives clock skew", func(t *testing.T) {
		root := t.TempDir()
		preMigDir := pgops.PreMigrationBackupsDir(root)
		base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

		protected := writeFakeValidBackup(t, preMigDir, "backup-protected", base.Add(-2*time.Hour))
		writeFakeValidBackup(t, preMigDir, "backup-old", base.Add(-1*time.Hour))
		writeFakeValidBackup(t, preMigDir, "backup-newest", base)

		res, err := pgops.PrunePreMigrationBackups(t.Context(), root, pgops.PreMigrationRetentionOptions{
			Keep:        1,
			ProtectPath: protected.Dir,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(res.Kept, []string{"backup-newest", "backup-protected"}) {
			t.Fatalf("expected newest and protected kept, got %v", res.Kept)
		}
		if !slices.Equal(res.Removed, []string{"backup-old"}) {
			t.Fatalf("expected only backup-old removed, got %v", res.Removed)
		}
	})

	t.Run("symlink pre-migration directory fails closed", func(t *testing.T) {
		root := t.TempDir()
		victim := t.TempDir()
		writeFakeValidBackup(t, victim, "backup-1", time.Now().UTC().Add(-2*time.Hour))
		writeFakeValidBackup(t, victim, "backup-2", time.Now().UTC().Add(-1*time.Hour))
		if err := os.MkdirAll(filepath.Join(root, "backups"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, pgops.PreMigrationBackupsDir(root)); err != nil {
			t.Fatal(err)
		}
		if _, err := pgops.PrunePreMigrationBackups(t.Context(), root, pgops.PreMigrationRetentionOptions{Keep: 1}); err == nil {
			t.Fatal("expected symlink pre-migration dir to fail closed")
		}
		if _, err := os.Stat(filepath.Join(victim, "backup-1")); err != nil {
			t.Fatalf("symlink target must remain untouched: %v", err)
		}
	})
}

func TestPreMigrationRetentionDryRunMatchesActualFreedBytes(t *testing.T) {
	root := t.TempDir()
	preMigDir := pgops.PreMigrationBackupsDir(root)
	base := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)

	for i := 1; i <= 5; i++ {
		writeFakeValidBackup(t, preMigDir, fmt.Sprintf("backup-%02d", i), base.Add(time.Duration(i)*time.Minute))
	}

	dryRes, err := pgops.PrunePreMigrationBackups(t.Context(), root, pgops.PreMigrationRetentionOptions{
		Keep:   3,
		DryRun: true,
	})
	if err != nil {
		t.Fatalf("dry run failed: %v", err)
	}
	if !dryRes.DryRun || len(dryRes.Removed) != 2 || dryRes.FreedBytes <= 0 {
		t.Fatalf("unexpected dry run result: %+v", dryRes)
	}
	// All 5 snapshots must still exist after dry-run.
	for i := 1; i <= 5; i++ {
		if _, err := os.Stat(filepath.Join(preMigDir, fmt.Sprintf("backup-%02d", i))); err != nil {
			t.Fatalf("dry run deleted backup-%02d: %v", i, err)
		}
	}

	realRes, err := pgops.PrunePreMigrationBackups(t.Context(), root, pgops.PreMigrationRetentionOptions{Keep: 3})
	if err != nil {
		t.Fatalf("actual prune failed: %v", err)
	}
	if realRes.FreedBytes != dryRes.FreedBytes {
		t.Fatalf("freed bytes mismatch: dry=%d actual=%d", dryRes.FreedBytes, realRes.FreedBytes)
	}
	if !slices.Equal(realRes.Removed, dryRes.Removed) {
		t.Fatalf("removed mismatch: dry=%v actual=%v", dryRes.Removed, realRes.Removed)
	}
}

func TestPreMigrationRetentionPostgresLogNoOpAndSymlink(t *testing.T) {
	t.Run("missing and below threshold are no-ops", func(t *testing.T) {
		root := t.TempDir()
		res, err := pgops.RotatePostgresLog(t.Context(), root, pgops.PostgresLogRotateOptions{MaxBytes: 1024})
		if err != nil || res.Rotated || res.FreedBytes != 0 {
			t.Fatalf("expected missing log no-op, got %+v err=%v", res, err)
		}

		logPath := pgops.PostgresLogPath(root)
		payload := bytes.Repeat([]byte("a"), 512)
		if err := os.WriteFile(logPath, payload, 0600); err != nil {
			t.Fatal(err)
		}
		res, err = pgops.RotatePostgresLog(t.Context(), root, pgops.PostgresLogRotateOptions{MaxBytes: 1024})
		if err != nil || res.Rotated || res.FreedBytes != 0 || res.BeforeBytes != 512 || res.AfterBytes != 512 {
			t.Fatalf("expected below-limit no-op, got %+v err=%v", res, err)
		}
	})

	t.Run("symlink postgres.log fails closed", func(t *testing.T) {
		root := t.TempDir()
		victim := filepath.Join(t.TempDir(), "victim.log")
		if err := os.WriteFile(victim, bytes.Repeat([]byte("x"), 4096), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, pgops.PostgresLogPath(root)); err != nil {
			t.Fatal(err)
		}
		if _, err := pgops.RotatePostgresLog(t.Context(), root, pgops.PostgresLogRotateOptions{MaxBytes: 1024}); err == nil {
			t.Fatal("expected symlink postgres.log to fail closed")
		}
		info, err := os.Stat(victim)
		if err != nil || info.Size() != 4096 {
			t.Fatalf("symlink victim must remain untouched, size=%d err=%v", info.Size(), err)
		}
	})
}

func TestPreMigrationRetentionPostgresLogCopyTruncateLiveFD(t *testing.T) {
	root := t.TempDir()
	logPath := pgops.PostgresLogPath(root)

	// Simulate a running postgres process holding postgres.log open with O_APPEND.
	writer, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	initial := strings.Repeat("old-log-entry\n", 200) + "TAIL-MARKER-1234567890\n"
	if _, err := writer.WriteString(initial); err != nil {
		t.Fatal(err)
	}
	beforeStat, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}

	opts := pgops.PostgresLogRotateOptions{MaxBytes: 1024, ArchiveMaxBytes: 256, KeepArchives: 2}
	dryOpts := opts
	dryOpts.DryRun = true
	dryRes, err := pgops.RotatePostgresLog(t.Context(), root, dryOpts)
	if err != nil {
		t.Fatalf("dry-run rotate failed: %v", err)
	}
	if !dryRes.DryRun || !dryRes.Rotated || dryRes.FreedBytes != int64(len(initial))-256 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	if _, err := os.Stat(logPath + ".1"); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create archive, err=%v", err)
	}

	res, err := pgops.RotatePostgresLog(t.Context(), root, opts)
	if err != nil {
		t.Fatalf("rotate failed: %v", err)
	}
	if !res.Rotated || res.FreedBytes != dryRes.FreedBytes || res.AfterBytes != 256 {
		t.Fatalf("unexpected rotate result: %+v (dry=%+v)", res, dryRes)
	}
	afterStat, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeStat, afterStat) {
		t.Fatal("copy-truncate must preserve postgres.log inode for live pg_ctl writer")
	}
	if afterStat.Size() != 0 {
		t.Fatalf("expected truncated postgres.log size 0, got %d", afterStat.Size())
	}
	archived, err := os.ReadFile(logPath + ".1")
	if err != nil {
		t.Fatalf("read archive .1: %v", err)
	}
	if len(archived) != 256 || !strings.HasSuffix(string(archived), "TAIL-MARKER-1234567890\n") {
		t.Fatalf("unexpected archive tail: len=%d content=%q", len(archived), string(archived))
	}

	// Subsequent writes from the live O_APPEND fd must start cleanly at offset 0.
	const postLine = "after-rotation-line\n"
	if _, err := writer.WriteString(postLine); err != nil {
		t.Fatal(err)
	}
	liveContent, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(liveContent) != postLine {
		t.Fatalf("expected live writer output %q, got %q", postLine, string(liveContent))
	}
}

func TestPreMigrationRetentionPostgresLogRollingArchives(t *testing.T) {
	root := t.TempDir()
	logPath := pgops.PostgresLogPath(root)
	opts := pgops.PostgresLogRotateOptions{MaxBytes: 1024, ArchiveMaxBytes: 256, KeepArchives: 2}

	for round := 1; round <= 3; round++ {
		payload := strings.Repeat(fmt.Sprintf("round-%d-log-line\n", round), 120) + fmt.Sprintf("END-%d\n", round)
		if err := os.WriteFile(logPath, []byte(payload), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := pgops.RotatePostgresLog(t.Context(), root, opts)
		if err != nil {
			t.Fatalf("round %d rotate failed: %v", round, err)
		}
		if !r.Rotated || r.FreedBytes <= 0 {
			t.Fatalf("round %d expected positive freed bytes, got %+v", round, r)
		}
	}
	if _, err := os.Stat(logPath + ".3"); !os.IsNotExist(err) {
		t.Fatalf("expected .3 archive not to exist, err=%v", err)
	}
	raw1, err := os.ReadFile(logPath + ".1")
	if err != nil || !strings.HasSuffix(string(raw1), "END-3\n") {
		t.Fatalf("expected newest tail in .1, got %q err=%v", string(raw1), err)
	}
	raw2, err := os.ReadFile(logPath + ".2")
	if err != nil || !strings.HasSuffix(string(raw2), "END-2\n") {
		t.Fatalf("expected previous tail in .2, got %q err=%v", string(raw2), err)
	}
}

func TestPreMigrationRetentionBackupSchedulerIntegration(t *testing.T) {
	root := t.TempDir()
	backupsDir := filepath.Join(root, "backups")
	preMigDir := pgops.PreMigrationBackupsDir(root)
	base := time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)

	// Seed 2 regular backups and 5 pre-migration snapshots.
	writeFakeValidBackup(t, backupsDir, "backup-reg-1", base.Add(-12*time.Hour))
	writeFakeValidBackup(t, backupsDir, "backup-reg-2", base.Add(-6*time.Hour))
	for i := 1; i <= 5; i++ {
		writeFakeValidBackup(t, preMigDir, fmt.Sprintf("backup-pm-%02d", i), base.Add(time.Duration(i)*time.Minute))
	}
	logPath := pgops.PostgresLogPath(root)
	if err := os.WriteFile(logPath, bytes.Repeat([]byte("log\n"), 1024), 0600); err != nil {
		t.Fatal(err)
	}

	sched := pgops.NewBackupScheduler(BackupScheduleConfig{
		DataDir:                 root,
		BackupsDir:              backupsDir,
		Interval:                6 * time.Hour,
		Keep:                    5,
		PreMigrationKeep:        3,
		PostgresLogMaxBytes:     1024,
		PostgresLogKeepArchives: 2,
		CreateFunc: func(ctx context.Context, opts BackupCreateOptions) (BackupCreateResult, error) {
			return writeFakeValidBackup(t, opts.OutDir, "backup-reg-3", base), nil
		},
	})
	sched.RunOnce()

	// Pre-migration pruned to newest 3.
	preEntries, err := os.ReadDir(preMigDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(preEntries) != 3 {
		t.Fatalf("expected 3 pre-migration backups after RunOnce, got %d", len(preEntries))
	}
	// Regular backups remain intact (2 existing + 1 created = 3, well under Keep=5).
	for _, name := range []string{"backup-reg-1", "backup-reg-2", "backup-reg-3"} {
		if _, err := BackupVerify(t.Context(), filepath.Join(backupsDir, name)); err != nil {
			t.Fatalf("regular backup %s must remain valid: %v", name, err)
		}
	}
	// postgres.log was rotated and truncated.
	info, err := os.Stat(logPath)
	if err != nil || info.Size() != 0 {
		t.Fatalf("expected postgres.log truncated to 0, size=%d err=%v", info.Size(), err)
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated postgres.log.1: %v", err)
	}
}
