package pgops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// PreMigrationBackupsSubdir is the subdirectory under <dataRoot>/backups
	// reserved for pre-migration snapshots.
	PreMigrationBackupsSubdir = "pre-migration"

	// DefaultPreMigrationBackupKeep is the number of newest verified pre-migration
	// snapshots retained after a successful schema migration or scheduled cleanup.
	DefaultPreMigrationBackupKeep = 3

	// PostgresLogFileName is the log file passed to pg_ctl -l inside a Desk data root.
	PostgresLogFileName = "postgres.log"

	// DefaultPostgresLogMaxBytes is the size threshold (10 MiB) above which
	// postgres.log is rotated and truncated in place.
	DefaultPostgresLogMaxBytes int64 = 10 * 1024 * 1024

	// DefaultPostgresLogArchiveMaxBytes caps tail bytes copied into postgres.log.1
	// so rotation reclaims space immediately even after unbounded log growth.
	DefaultPostgresLogArchiveMaxBytes int64 = 1 * 1024 * 1024

	// DefaultPostgresLogKeepArchives is the number of rotated postgres.log.<N>
	// archives retained alongside the active postgres.log.
	DefaultPostgresLogKeepArchives = 2
)

// PreMigrationRetentionOptions configures PrunePreMigrationBackups.
type PreMigrationRetentionOptions struct {
	// Keep is the number of newest verified pre-migration snapshots to retain.
	// Zero defaults to DefaultPreMigrationBackupKeep (3); negative values are rejected.
	Keep int
	// ProtectPath is an optional snapshot directory path that must never be deleted
	// (e.g. the snapshot just taken before a migration, even under clock skew).
	ProtectPath string
	// DryRun computes Kept, Removed, and FreedBytes without deleting files.
	DryRun bool
}

// PreMigrationRetentionResult summarizes kept and removed pre-migration snapshots.
type PreMigrationRetentionResult struct {
	Root         string   `json:"root"`
	Keep         int      `json:"keep"`
	DryRun       bool     `json:"dry_run"`
	Kept         []string `json:"kept"`
	Removed      []string `json:"removed"`
	RemovedPaths []string `json:"removed_paths,omitempty"`
	FreedBytes   int64    `json:"freed_bytes"`
}

// PostgresLogRotateOptions configures safe copy-truncate rotation for postgres.log.
type PostgresLogRotateOptions struct {
	// MaxBytes is the size threshold above which postgres.log is rotated.
	// Values <= 0 default to DefaultPostgresLogMaxBytes.
	MaxBytes int64
	// ArchiveMaxBytes caps tail bytes copied into postgres.log.1.
	// Values <= 0 default to min(DefaultPostgresLogArchiveMaxBytes, MaxBytes/2).
	ArchiveMaxBytes int64
	// KeepArchives is the number of rotated postgres.log.<N> archives to retain.
	// Values <= 0 default to DefaultPostgresLogKeepArchives.
	KeepArchives int
	// DryRun computes expected rotation and FreedBytes without modifying files.
	DryRun bool
}

// PostgresLogRotateResult summarizes safe copy-truncate rotation of postgres.log.
type PostgresLogRotateResult struct {
	Path            string   `json:"path"`
	DryRun          bool     `json:"dry_run"`
	Rotated         bool     `json:"rotated"`
	BeforeBytes     int64    `json:"before_bytes"`
	AfterBytes      int64    `json:"after_bytes"`
	ArchivedBytes   int64    `json:"archived_bytes"`
	FreedBytes      int64    `json:"freed_bytes"`
	ArchivePath     string   `json:"archive_path,omitempty"`
	RemovedArchives []string `json:"removed_archives,omitempty"`
}

// PreMigrationBackupsDir returns <dataRoot>/backups/pre-migration.
func PreMigrationBackupsDir(dataRoot string) string {
	return filepath.Join(dataRoot, "backups", PreMigrationBackupsSubdir)
}

// PostgresLogPath returns <dataRoot>/postgres.log.
func PostgresLogPath(dataRoot string) string {
	return filepath.Join(dataRoot, PostgresLogFileName)
}

// PrunePreMigrationBackups retains the newest Keep verified pre-migration snapshots
// inside <dataRoot>/backups/pre-migration and deletes older snapshots. Regular backups
// in <dataRoot>/backups, the newest valid snapshot, ProtectPath, symlinks, and hidden
// in-progress directories are never deleted.
func PrunePreMigrationBackups(ctx context.Context, dataRoot string, opts PreMigrationRetentionOptions) (PreMigrationRetentionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PreMigrationRetentionResult{}, err
	}
	if opts.Keep < 0 {
		return PreMigrationRetentionResult{}, errors.New("параметр keep должен быть >= 1")
	}
	keep := opts.Keep
	if keep == 0 {
		keep = DefaultPreMigrationBackupKeep
	}
	if strings.TrimSpace(dataRoot) == "" {
		return PreMigrationRetentionResult{}, errors.New("укажите каталог данных")
	}
	absDataRoot, err := filepath.Abs(dataRoot)
	if err != nil {
		return PreMigrationRetentionResult{}, err
	}
	preMigDir := PreMigrationBackupsDir(absDataRoot)
	res := PreMigrationRetentionResult{
		Root:    preMigDir,
		Keep:    keep,
		DryRun:  opts.DryRun,
		Kept:    []string{},
		Removed: []string{},
	}
	info, err := os.Lstat(preMigDir)
	if errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return res, fmt.Errorf("каталог pre-migration копий %s должен быть обычным каталогом", preMigDir)
	}

	var protectedAbs string
	if strings.TrimSpace(opts.ProtectPath) != "" {
		if abs, absErr := filepath.Abs(opts.ProtectPath); absErr == nil {
			protectedAbs = abs
		}
	}

	valid, err := scanVerifiedPreMigrationSnapshots(ctx, preMigDir)
	if err != nil {
		return res, err
	}
	for i, item := range valid {
		if i < keep || (protectedAbs != "" && item.fullPath == protectedAbs) {
			res.Kept = append(res.Kept, item.name)
			continue
		}
		sizeBytes := dirTreeSizeBytes(item.fullPath)
		if !opts.DryRun {
			st, statErr := os.Lstat(item.fullPath)
			if statErr != nil {
				return res, statErr
			}
			if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
				continue
			}
			if err := os.RemoveAll(item.fullPath); err != nil {
				return res, err
			}
		}
		res.Removed = append(res.Removed, item.name)
		res.RemovedPaths = append(res.RemovedPaths, item.fullPath)
		res.FreedBytes += sizeBytes
	}
	return res, nil
}

type preMigrationCandidate struct {
	name      string
	fullPath  string
	createdAt time.Time
}

func scanVerifiedPreMigrationSnapshots(ctx context.Context, preMigDir string) ([]preMigrationCandidate, error) {
	entries, err := os.ReadDir(preMigDir)
	if err != nil {
		return nil, err
	}
	var valid []preMigrationCandidate
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		full := filepath.Join(preMigDir, entry.Name())
		manifest, err := BackupVerify(ctx, full)
		if err != nil {
			continue
		}
		ts, ok := parseBackupTimestamp(manifest.CreatedAt)
		if !ok {
			continue
		}
		valid = append(valid, preMigrationCandidate{
			name:      entry.Name(),
			fullPath:  full,
			createdAt: ts,
		})
	}
	slices.SortFunc(valid, func(a, b preMigrationCandidate) int {
		if !a.createdAt.Equal(b.createdAt) {
			if a.createdAt.After(b.createdAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.name, a.name)
	})
	return valid, nil
}

func parseBackupTimestamp(raw string) (time.Time, bool) {
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err == nil {
		return ts, true
	}
	ts, err = time.Parse(time.RFC3339, raw)
	return ts, err == nil
}

func dirTreeSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() {
			return nil
		}
		if info, statErr := d.Info(); statErr == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total
}

type rotatedLogArchive struct {
	index int
	path  string
	size  int64
}

// RotatePostgresLog performs safe copy-truncate rotation of <dataRoot>/postgres.log
// when its size exceeds MaxBytes, preserving the open file inode for a running
// PostgreSQL server started via pg_ctl -l.
func RotatePostgresLog(ctx context.Context, dataRoot string, opts PostgresLogRotateOptions) (PostgresLogRotateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PostgresLogRotateResult{}, err
	}
	if strings.TrimSpace(dataRoot) == "" {
		return PostgresLogRotateResult{}, errors.New("укажите каталог данных")
	}
	absRoot, err := filepath.Abs(dataRoot)
	if err != nil {
		return PostgresLogRotateResult{}, err
	}
	logPath := PostgresLogPath(absRoot)
	res := PostgresLogRotateResult{
		Path:   logPath,
		DryRun: opts.DryRun,
	}

	maxBytes, archiveMaxBytes, keepArchives := normalizePostgresLogRotateOptions(opts)
	info, err := os.Lstat(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return res, fmt.Errorf("файл журнала %s должен быть обычным файлом", logPath)
	}

	archives, err := scanPostgresLogArchives(absRoot)
	if err != nil {
		return res, err
	}
	beforeTotal := info.Size()
	for _, a := range archives {
		beforeTotal += a.size
	}
	res.BeforeBytes = beforeTotal
	res.AfterBytes = beforeTotal

	needRotate := info.Size() > maxBytes
	if !needRotate {
		return pruneExcessPostgresLogArchives(res, archives, keepArchives, opts.DryRun)
	}

	copyLen := min(info.Size(), archiveMaxBytes)
	dropThreshold := keepArchives
	if copyLen <= 0 {
		dropThreshold = keepArchives + 1
	}

	var dropped []rotatedLogArchive
	var keptArchiveBytes int64
	for _, a := range archives {
		if a.index >= dropThreshold {
			dropped = append(dropped, a)
		} else {
			keptArchiveBytes += a.size
		}
	}

	res.Rotated = true
	res.ArchivedBytes = copyLen
	res.AfterBytes = copyLen + keptArchiveBytes
	res.FreedBytes = max(int64(0), beforeTotal-res.AfterBytes)
	if copyLen > 0 {
		res.ArchivePath = fmt.Sprintf("%s.1", logPath)
	}
	for _, a := range dropped {
		res.RemovedArchives = append(res.RemovedArchives, a.path)
	}
	if opts.DryRun {
		return res, nil
	}

	if err := executePostgresLogCopyTruncate(absRoot, logPath, info.Size(), copyLen, keepArchives, archives, dropped); err != nil {
		return res, err
	}
	return res, nil
}

func normalizePostgresLogRotateOptions(opts PostgresLogRotateOptions) (maxBytes, archiveMaxBytes int64, keepArchives int) {
	maxBytes = opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultPostgresLogMaxBytes
	}
	keepArchives = opts.KeepArchives
	if keepArchives <= 0 {
		keepArchives = DefaultPostgresLogKeepArchives
	}
	archiveMaxBytes = opts.ArchiveMaxBytes
	if archiveMaxBytes <= 0 {
		archiveMaxBytes = min(DefaultPostgresLogArchiveMaxBytes, maxBytes/2)
	}
	if archiveMaxBytes > maxBytes {
		archiveMaxBytes = maxBytes
	}
	return maxBytes, archiveMaxBytes, keepArchives
}

func scanPostgresLogArchives(absRoot string) ([]rotatedLogArchive, error) {
	entries, err := os.ReadDir(absRoot)
	if err != nil {
		return nil, err
	}
	prefix := PostgresLogFileName + "."
	var archives []rotatedLogArchive
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		suffix := strings.TrimPrefix(name, prefix)
		idx, err := strconv.Atoi(suffix)
		if err != nil || idx < 1 || strconv.Itoa(idx) != suffix {
			continue
		}
		full := filepath.Join(absRoot, name)
		info, err := os.Lstat(full)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("архивный журнал %s должен быть обычным файлом", full)
		}
		archives = append(archives, rotatedLogArchive{
			index: idx,
			path:  full,
			size:  info.Size(),
		})
	}
	slices.SortFunc(archives, func(a, b rotatedLogArchive) int {
		return cmp.Compare(a.index, b.index)
	})
	return archives, nil
}

func pruneExcessPostgresLogArchives(res PostgresLogRotateResult, archives []rotatedLogArchive, keepArchives int, dryRun bool) (PostgresLogRotateResult, error) {
	for _, a := range archives {
		if a.index <= keepArchives {
			continue
		}
		if !dryRun {
			if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return res, err
			}
		}
		res.RemovedArchives = append(res.RemovedArchives, a.path)
		res.FreedBytes += a.size
	}
	res.AfterBytes = max(int64(0), res.BeforeBytes-res.FreedBytes)
	return res, nil
}

func executePostgresLogCopyTruncate(absRoot, logPath string, fileSize, copyLen int64, keepArchives int, archives, dropped []rotatedLogArchive) error {
	// Remove archives beyond keepArchives first to free space before creating the temp archive.
	for _, a := range dropped {
		if a.index > keepArchives {
			if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}

	var tmpArchive string
	if copyLen > 0 {
		var err error
		tmpArchive, err = copyLogTailToTemp(absRoot, logPath, fileSize, copyLen)
		if err != nil {
			return err
		}
		defer func() {
			if tmpArchive != "" {
				_ = os.Remove(tmpArchive)
			}
		}()
	}

	// Remove the archive at keepArchives (if present) before shifting lower indices upward.
	for _, a := range dropped {
		if a.index == keepArchives {
			if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}

	if copyLen > 0 {
		byIndex := make(map[int]rotatedLogArchive, len(archives))
		for _, a := range archives {
			byIndex[a.index] = a
		}
		for i := keepArchives - 1; i >= 1; i-- {
			if a, ok := byIndex[i]; ok {
				dst := fmt.Sprintf("%s.%d", logPath, i+1)
				if err := os.Rename(a.path, dst); err != nil {
					return err
				}
			}
		}
		if err := os.Rename(tmpArchive, fmt.Sprintf("%s.1", logPath)); err != nil {
			return err
		}
		tmpArchive = ""
	}

	// Truncate postgres.log in place so a running postmaster holding the O_APPEND fd
	// continues writing at offset 0 of the same inode and disk space is freed immediately.
	f, err := os.OpenFile(logPath, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	truncErr := f.Truncate(0)
	closeErr := f.Close()
	return errors.Join(truncErr, closeErr)
}

func copyLogTailToTemp(absRoot, logPath string, fileSize, copyLen int64) (string, error) {
	src, err := os.Open(logPath)
	if err != nil {
		return "", err
	}
	defer src.Close()

	offset := max(int64(0), fileSize-copyLen)
	if _, err := src.Seek(offset, io.SeekStart); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(absRoot, ".postgres.log.rotate-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		return "", err
	}
	if _, err := io.CopyN(tmp, src, copyLen); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	cleanup = false
	return tmpPath, nil
}
