package pgops

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/runtimeconfig"
)

// The private launch directory is shared only with the parent that is waiting
// for Desk. Publish before the first progress marker without replacing files.
func PublishMigrationTimeout(dir string, timeout time.Duration) error {
	if dir == "" {
		return nil
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("недоступен приватный каталог запуска Desk")
	}
	f, err := os.OpenFile(filepath.Join(dir, "migration-idle-ms"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString(strconv.FormatInt(timeout.Milliseconds(), 10))
	return errors.Join(writeErr, f.Close())
}

func ScheduleForRoot(root string, b runtimeconfig.Backup) BackupScheduleConfig {
	cfg := BackupScheduleConfig{
		DataDir: root, BackupsDir: filepath.Join(root, "backups"), Interval: b.Interval, Keep: b.Keep,
		RunTimeout: b.Timeout, InitialDelay: defaultAutoBackupInitialDelay,
	}
	if b.Directory != "" {
		// A data root owns its rotation namespace even if two installations share a disk.
		cfg.BackupsDir = filepath.Join(b.Directory, fmt.Sprintf("vernier-%x", sha256.Sum256([]byte(root))))
		cfg.CheckTarget = func() error { return ensureBackupTarget(b.Directory, cfg.BackupsDir) }
	}
	return cfg
}

// Never recreate a missing external mount or follow a replaced destination.
func ensureBackupTarget(parent, dir string) error {
	if err := checkBackupDirectory(parent); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return checkBackupDirectory(dir)
}

func checkBackupDirectory(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || !deskkit.OwnedCheckPath(info) {
		return fmt.Errorf("каталог резервных копий %s должен принадлежать владельцу и иметь права 0700", dir)
	}
	return nil
}

// BackupStatus is an explicit, read-only inspection. It never starts PostgreSQL
// and verifies the same files that rotation would consider.
type BackupStatus struct {
	Directory string         `yaml:"directory"`
	Last      time.Time      `yaml:"last_valid,omitempty"`
	Overdue   bool           `yaml:"overdue"`
	Valid     int            `yaml:"valid"`
	Invalid   int            `yaml:"invalid"`
	Excess    int            `yaml:"above_keep"`
	Migration []SnapshotInfo `yaml:"pre_migration"`
}

type SnapshotInfo struct {
	CreatedAt string `yaml:"created_at"`
	Size      int64  `yaml:"bytes"`
}

func InspectBackups(ctx context.Context, root string, b runtimeconfig.Backup) (BackupStatus, error) {
	var s BackupStatus
	root, err := filepath.Abs(root)
	if err != nil {
		return s, err
	}
	if b.Directory != "" {
		if err := checkBackupDirectory(b.Directory); err != nil {
			return s, err
		}
	}
	s.Directory = ScheduleForRoot(root, b).BackupsDir
	for _, dir := range []string{s.Directory, filepath.Join(root, "backups", "pre-migration")} {
		if info, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return s, err
		} else if !info.IsDir() {
			return s, errors.New("ожидается каталог резервных копий без ссылок")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return s, err
		}
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), "backup-") {
				continue
			}
			if err := ctx.Err(); err != nil {
				return s, err
			}
			manifest, err := BackupVerify(ctx, filepath.Join(dir, e.Name()))
			stamp, parseErr := time.Parse(time.RFC3339Nano, manifest.CreatedAt)
			if err != nil || parseErr != nil {
				s.Invalid++
				continue
			}
			if dir == s.Directory {
				s.Valid++
				if stamp.After(s.Last) {
					s.Last = stamp
				}
			} else {
				s.Migration = append(s.Migration, SnapshotInfo{manifest.CreatedAt, manifest.SizeBytes})
			}
		}
	}
	s.Excess = max(0, s.Valid-b.Keep)
	s.Overdue = AutoBackupEnabled() && (s.Last.IsZero() || time.Since(s.Last) > 2*b.Interval)
	return s, ctx.Err()
}

// AutoBackupEnabledFromConfig reports whether automatic backups are enabled in runtimeconfig.Database.
func AutoBackupEnabledFromConfig(cfg runtimeconfig.Database) bool {
	return runtimeconfig.BoolValue(cfg.AutoBackup, true)
}

func AutoBackupEnabled() bool {
	return AutoBackupEnabledFromConfig(loadDatabaseConfig())
}
