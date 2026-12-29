package pgops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vernier/internal/runtimeconfig"
)

const (
	defaultAutoBackupInterval     = runtimeconfig.BackupInterval
	defaultAutoBackupKeep         = runtimeconfig.BackupKeep
	defaultAutoBackupTimeout      = runtimeconfig.BackupTimeout
	defaultAutoBackupInitialDelay = 60 * time.Second
)

// BackupScheduleConfig configures the periodic local PG17 backup scheduler.
type BackupScheduleConfig struct {
	CheckTarget             func() error
	DataDir                 string
	BackupsDir              string
	Interval                time.Duration
	Keep                    int
	PreMigrationKeep        int
	PostgresLogMaxBytes     int64
	PostgresLogKeepArchives int
	InitialDelay            time.Duration
	RunTimeout              time.Duration
	Now                     func() time.Time
	CreateFunc              func(ctx context.Context, opts BackupCreateOptions) (BackupCreateResult, error)
	PruneFunc               func(ctx context.Context, backupsRoot string, keep int) (BackupPruneResult, error)
}

type BackupScheduler struct {
	cfg    BackupScheduleConfig
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func NewBackupScheduler(cfg BackupScheduleConfig) *BackupScheduler {
	if strings.TrimSpace(cfg.BackupsDir) == "" && strings.TrimSpace(cfg.DataDir) != "" {
		cfg.BackupsDir = filepath.Join(cfg.DataDir, "backups")
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultAutoBackupInterval
	}
	if cfg.Keep < 1 {
		cfg.Keep = defaultAutoBackupKeep
	}
	if cfg.PreMigrationKeep < 1 {
		cfg.PreMigrationKeep = DefaultPreMigrationBackupKeep
	}
	if cfg.PostgresLogMaxBytes <= 0 {
		cfg.PostgresLogMaxBytes = DefaultPostgresLogMaxBytes
	}
	if cfg.PostgresLogKeepArchives < 1 {
		cfg.PostgresLogKeepArchives = DefaultPostgresLogKeepArchives
	}
	if cfg.RunTimeout <= 0 {
		cfg.RunTimeout = defaultAutoBackupTimeout
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	if cfg.CreateFunc == nil {
		cfg.CreateFunc = BackupCreate
	}
	if cfg.PruneFunc == nil {
		cfg.PruneFunc = BackupPrune
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &BackupScheduler{
		cfg:    cfg,
		ctx:    ctx,
		cancel: cancel,
	}
}

// Start launches the background backup loop. On startup, if no valid backup
// exists or the latest backup is older than Interval (e.g. >6h idle), a backup
// is triggered after InitialDelay; subsequent backups run every Interval with
// atomic writes and rolling rotation keeping the newest Keep copies.
func (s *BackupScheduler) Start() {
	if s == nil {
		return
	}
	s.wg.Add(1)
	go s.loop()
}

// Stop cancels the scheduler and waits for any in-flight backup to exit.
func (s *BackupScheduler) Stop() {
	if s == nil {
		return
	}
	s.cancel()
	s.wg.Wait()
}

func (s *BackupScheduler) loop() {
	defer s.wg.Done()

	if s.cfg.InitialDelay > 0 {
		timer := time.NewTimer(s.cfg.InitialDelay)
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}

	nextDelay := s.InitialWaitDuration()
	if nextDelay <= 0 {
		s.RunOnce()
		nextDelay = s.cfg.Interval
	}

	timer := time.NewTimer(nextDelay)
	defer timer.Stop()

	for {
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
			s.RunOnce()
			timer.Reset(s.cfg.Interval)
		}
	}
}

// initialWaitDuration returns 0 when a backup is due immediately (no valid backup
// yet, or the latest valid backup is at least Interval old), or the remaining
// wait time until the next scheduled backup.
func (s *BackupScheduler) InitialWaitDuration() time.Duration {
	latest, ok := latestBackupTimestamp(s.cfg.BackupsDir)
	if !ok {
		return 0
	}
	age := s.cfg.Now().Sub(latest)
	if age >= s.cfg.Interval {
		return 0
	}
	if age < 0 {
		return s.cfg.Interval
	}
	return s.cfg.Interval - age
}

func (s *BackupScheduler) targetReady() bool {
	if s.cfg.CheckTarget != nil {
		if err := s.cfg.CheckTarget(); err != nil {
			slog.Warn(fmt.Sprintf("auto-backup: %v", err))
			return false
		}
	}
	return true
}

func (s *BackupScheduler) RunOnce() {
	if s.ctx.Err() != nil || !s.targetReady() {
		return
	}
	runCtx, cancel := context.WithTimeout(s.ctx, s.cfg.RunTimeout)
	defer cancel()

	s.runMaintenance(runCtx)

	res, err := s.cfg.CreateFunc(runCtx, BackupCreateOptions{
		DataDir: s.cfg.DataDir,
		OutDir:  s.cfg.BackupsDir,
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) && s.ctx.Err() == nil {
			slog.Warn(fmt.Sprintf("auto-backup: create failed for %s: %s", s.cfg.DataDir, SanitizeDSN(err.Error())))
		}
		return
	}

	if !s.targetReady() {
		return
	}
	pruneRes, pruneErr := s.cfg.PruneFunc(runCtx, s.cfg.BackupsDir, s.cfg.Keep)
	if pruneErr != nil {
		if !errors.Is(pruneErr, context.Canceled) && s.ctx.Err() == nil {
			slog.Warn(fmt.Sprintf("auto-backup: created %s, prune failed: %v", res.Dir, pruneErr))
		}
		return
	}
	slog.Info(fmt.Sprintf("auto-backup: created %s (size=%d, kept=%d, removed=%d)", res.Dir, res.Manifest.SizeBytes, len(pruneRes.Kept), len(pruneRes.Removed)))
}

func (s *BackupScheduler) runMaintenance(ctx context.Context) {
	if strings.TrimSpace(s.cfg.DataDir) == "" || ctx.Err() != nil {
		return
	}
	if res, err := PrunePreMigrationBackups(ctx, s.cfg.DataDir, PreMigrationRetentionOptions{
		Keep: s.cfg.PreMigrationKeep,
	}); err != nil {
		if !errors.Is(err, context.Canceled) && s.ctx.Err() == nil {
			slog.Warn(fmt.Sprintf("auto-backup: pre-migration prune failed for %s: %v", s.cfg.DataDir, err))
		}
	} else if len(res.Removed) > 0 {
		slog.Info(fmt.Sprintf("auto-backup: pruned pre-migration backups in %s (kept=%d, removed=%d, freed_bytes=%d)", res.Root, len(res.Kept), len(res.Removed), res.FreedBytes))
	}
	if res, err := RotatePostgresLog(ctx, s.cfg.DataDir, PostgresLogRotateOptions{
		MaxBytes:     s.cfg.PostgresLogMaxBytes,
		KeepArchives: s.cfg.PostgresLogKeepArchives,
	}); err != nil {
		if !errors.Is(err, context.Canceled) && s.ctx.Err() == nil {
			slog.Warn(fmt.Sprintf("auto-backup: postgres.log rotate failed for %s: %v", s.cfg.DataDir, err))
		}
	} else if res.Rotated || res.FreedBytes > 0 {
		slog.Info(fmt.Sprintf("auto-backup: rotated %s (before=%d, after=%d, freed_bytes=%d)", res.Path, res.BeforeBytes, res.AfterBytes, res.FreedBytes))
	}
}

// latestBackupTimestamp scans backupsDir for valid backup manifests and returns
// the newest CreatedAt timestamp.
func latestBackupTimestamp(backupsDir string) (time.Time, bool) {
	if strings.TrimSpace(backupsDir) == "" {
		return time.Time{}, false
	}
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		return time.Time{}, false
	}
	var latest time.Time
	found := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(backupsDir, entry.Name(), BackupManifestFile))
		if err != nil {
			continue
		}
		var m BackupManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		if m.Version != BackupManifestVersion || m.SchemaVersion != SupportedSchemaVersion {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, m.CreatedAt)
		if err != nil {
			ts, err = time.Parse(time.RFC3339, m.CreatedAt)
			if err != nil {
				continue
			}
		}
		if !found || ts.After(latest) {
			latest = ts
			found = true
		}
	}
	return latest, found
}

func StartBackupScheduler(root string, settings runtimeconfig.Backup) *BackupScheduler {
	if !AutoBackupEnabled() {
		return nil
	}
	sched := NewBackupScheduler(ScheduleForRoot(root, settings))
	sched.Start()
	return sched
}
