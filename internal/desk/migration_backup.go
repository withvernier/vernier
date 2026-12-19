package desk

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// The caller holds desk.lock and has checked both project and schema version.
func (a *App) migrateOnOpen(ctx context.Context, root string, exists bool) error {
	if !exists {
		_, err := a.migrate(ctx)
		return err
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
	if _, err := a.migrate(ctx); err != nil {
		return fmt.Errorf("ошибка миграции, резервная копия сохранена в %s: %w", dir, err)
	}
	return nil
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
	discovered, err := discoverExtraMigrations(extraMigrationFS, extraMigrationsDir)
	if err != nil || len(discovered) == 0 {
		return false, err
	}
	var executed []string
	extras, err := newExtraMigrationProvider(sqlDB, discovered, &executed)
	if err != nil {
		return false, err
	}
	return extras.HasPending(ctx)
}

// Keep upgrade snapshots out of the scheduler's rotation. Publish only verified
// backups, and retain them even when a later migration fails.
func (a *App) backupBeforeMigration(ctx context.Context, root string) (string, error) {
	bin, err := resolvePGClientToolBinDir(ctx, a.bin, "pg_dump")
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
	if _, err := createRunningBackup(ctx, root, bin, BackupCreateOptions{BackupDir: tmp}); err != nil {
		return "", err
	}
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
	if err := syncDirDurable(tmp); err != nil {
		return "", err
	}
	dir := filepath.Join(parent, "backup-"+time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.Rename(tmp, dir); err != nil {
		return "", err
	}
	for _, path := range []string{parent, filepath.Dir(parent), root} {
		if err := syncDirDurable(path); err != nil {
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
	if err := syncFileDurableHook(f); err != nil {
		_ = f.Close()
		return fmt.Errorf("синхронизация %s: %w", filepath.Base(path), err)
	}
	return f.Close()
}
