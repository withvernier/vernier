package desk

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/stdlib"

	"vernier/internal/desk/pgops"
	"vernier/internal/runtimeconfig"
)

const (
	SupportedSchemaVersion = pgops.SupportedSchemaVersion
	BackupManifestVersion  = pgops.BackupManifestVersion
	BackupManifestFile     = pgops.BackupManifestFile
	BackupDumpFile         = pgops.BackupDumpFile
)

// These aliases preserve the original manifest format and the CLI's public API.
type (
	BackupManifest       = pgops.BackupManifest
	BackupCreateOptions  = pgops.BackupCreateOptions
	BackupCreateResult   = pgops.BackupCreateResult
	BackupRestoreOptions = pgops.BackupRestoreOptions
	BackupRestoreResult  = pgops.BackupRestoreResult
	BackupPruneResult    = pgops.BackupPruneResult
)

// SanitizeDSN strips passwords and secret URI or libpq parameters.
func SanitizeDSN(raw string) string { return pgops.SanitizeDSN(raw) }

type BackupStatus = pgops.BackupStatus
type SnapshotInfo = pgops.SnapshotInfo
type BackupScheduleConfig = pgops.BackupScheduleConfig

func AutoBackupEnabled() bool { return pgops.AutoBackupEnabled() }
func InspectBackups(ctx context.Context, root string, b runtimeconfig.Backup) (BackupStatus, error) {
	return pgops.InspectBackups(ctx, root, b)
}

// BackupCreate dumps the local schema and atomically writes its manifest.
func BackupCreate(ctx context.Context, opts BackupCreateOptions) (BackupCreateResult, error) {
	return pgops.BackupCreate(ctx, opts)
}

// BackupVerify validates a manifest and its dump.
func BackupVerify(ctx context.Context, backupDir string) (BackupManifest, error) {
	return pgops.BackupVerify(ctx, backupDir)
}

// BackupRestore applies a verified dump using the same extension SQL as Desk migrations.
func BackupRestore(ctx context.Context, opts BackupRestoreOptions) (BackupRestoreResult, error) {
	return pgops.BackupRestore(ctx, opts, createTrgmExtensionSQL)
}

// BackupPrune retains the newest valid backup directories.
func BackupPrune(ctx context.Context, backupsRoot string, keep int) (BackupPruneResult, error) {
	return pgops.BackupPrune(ctx, backupsRoot, keep)
}

// Keep the CLI and embedders on the original Desk API as the runtime moves to pgops.
type (
	PGMode       = pgops.PGMode
	PGResolution = pgops.PGResolution
)

const (
	PGModeAuto    = pgops.PGModeAuto
	PGModeSystem  = pgops.PGModeSystem
	PGModeManaged = pgops.PGModeManaged
)

// ParsePGMode validates a PostgreSQL runtime mode string (empty defaults to auto).
func ParsePGMode(raw string) (PGMode, error) { return pgops.ParsePGMode(raw) }

// PGModeFromEnv parses VRN_PG_MODE (defaults to auto).
func PGModeFromEnv() (PGMode, error) { return pgops.PGModeFromEnv() }

// The caller holds desk.lock and has checked both project and schema version.
func (a *App) migrateOnOpen(ctx context.Context, root string, exists bool) error {
	if !exists {
		return a.applyStartupMigrations(ctx)
	}
	pending, err := a.migrationsPending(ctx)
	if err != nil {
		return fmt.Errorf("проверка миграций хранилища: %w", err)
	}
	if !pending {
		// Optional search support may become available between restarts.
		a.ensureTrgm(ctx, newMigrationSession())
		return nil
	}
	dir, err := a.backupBeforeMigration(ctx, root)
	if err != nil {
		return fmt.Errorf("миграция не начата, не удалось сохранить резервную копию: %w", err)
	}
	log.Printf("Резервная копия перед миграцией: %s", dir)
	if err := a.applyStartupMigrations(ctx); err != nil {
		return fmt.Errorf("ошибка миграции, резервная копия сохранена в %s: %w", dir, err)
	}
	return nil
}

func (a *App) applyStartupMigrations(ctx context.Context) error {
	markStartupPhase("migrate")
	if _, err := a.migrate(ctx); err != nil {
		return err
	}
	markStartupPhase("complete")
	return nil
}

// Startup clients own the private directory and can leave at any point. The
// markers are optional diagnostics and do not participate in backup durability.
func markStartupPhase(phase string) string {
	dir := os.Getenv("VRN_DESK_STARTUP_DIR")
	if dir == "" {
		return ""
	}
	marker := filepath.Join(dir, phase)
	if err := os.Mkdir(marker, 0700); err != nil {
		return ""
	}
	return marker
}

func watchStartupDumpGrowth(ctx context.Context, dumpPath, marker string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var size int64
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if dump, err := os.Stat(dumpPath); err == nil && dump.Size() > size {
				size = dump.Size()
				if err := os.Chtimes(marker, now, now); err != nil {
					return
				}
			}
		}
	}
}

func (a *App) migrationsPending(ctx context.Context) (bool, error) {
	// Even HasPending creates missing Goose tables. Detect legacy databases
	// first, including the missing-reply case that resets the version history.
	var base, reply, extra bool
	if err := a.db.QueryRow(ctx, mustLoadMigrationSQL("probe_goose_state.sql")).Scan(&base, &reply, &extra); err != nil {
		return false, err
	}
	if !base || !reply || !extra {
		return true, nil
	}

	sqlDB := stdlib.OpenDBFromPool(a.db)
	defer sqlDB.Close()
	provider, err := newMigrationProvider(sqlDB, newMigrationSession())
	if err != nil {
		return false, err
	}
	if pending, err := provider.HasPending(ctx); err != nil || pending {
		return pending, err
	}
	for _, m := range probedMigrations {
		if applied, err := a.migrationApplied(ctx, m.probe, m.label); err != nil || !applied {
			return !applied, err
		}
	}
	discovered, err := pgops.DiscoverExtraMigrations(extraMigrationFS, extraMigrationsDir)
	if err != nil || len(discovered) == 0 {
		return false, err
	}
	var executed []string
	extras, err := pgops.NewExtraMigrationProvider(sqlDB, discovered, &executed)
	if err != nil {
		return false, err
	}
	return extras.HasPending(ctx)
}

// Keep upgrade snapshots out of the scheduler's rotation. Publish only verified
// backups, and retain them even when a later migration fails.
func (a *App) backupBeforeMigration(ctx context.Context, root string) (string, error) {
	bin, err := a.pg.DumpClient(ctx)
	if err != nil {
		return "", err
	}
	parent := filepath.Join(root, "backups", "pre-migration")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(parent, ".pending-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if marker := markStartupPhase("backup"); marker != "" {
		progressCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go watchStartupDumpGrowth(progressCtx, filepath.Join(tmp, BackupDumpFile+".tmp"), marker)
	}
	if _, err := pgops.CreateRunningBackup(ctx, root, bin, BackupCreateOptions{BackupDir: tmp}); err != nil {
		return "", err
	}
	markStartupPhase("verify")
	manifest, err := BackupVerify(ctx, tmp)
	if err != nil {
		return "", err
	}
	if manifest.SizeBytes <= 0 {
		return "", fmt.Errorf("pg_dump создал пустой дамп")
	}
	if manifest.Project != a.project {
		return "", fmt.Errorf("проект резервной копии не совпадает с проектом хранилища")
	}
	for _, name := range []string{manifest.DumpFile, BackupManifestFile} {
		if err := syncBackupFile(filepath.Join(tmp, name)); err != nil {
			return "", err
		}
	}
	if err := pgops.SyncDirDurable(tmp); err != nil {
		return "", err
	}
	dir := filepath.Join(parent, "backup-"+time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.Rename(tmp, dir); err != nil {
		return "", err
	}
	for _, path := range []string{parent, filepath.Dir(parent), root} {
		if err := pgops.SyncDirDurable(path); err != nil {
			return "", fmt.Errorf("синхронизация %s: %w", path, err)
		}
	}
	return dir, nil
}

func syncBackupFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := pgops.SyncFileDurable(f); err != nil {
		_ = f.Close()
		return fmt.Errorf("синхронизация %s: %w", filepath.Base(path), err)
	}
	return f.Close()
}
