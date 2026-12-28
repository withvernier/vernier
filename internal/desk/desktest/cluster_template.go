package desktest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

const (
	initDBTemplatePrefix  = "pgtest-initdb-"
	initDBTemplateHashLen = 16
)

var pgVersionCache sync.Map // clean binDir -> version output string

// ClonePGDataDir clones a stopped PostgreSQL data directory from src to dst
// using copy-on-write when supported (APFS cp -cR on macOS) and enforces 0700.
func ClonePGDataDir(src, dst string) error {
	return clonePGDataDir(src, dst)
}

// BlankPGData returns the path to this cluster's clean post-initdb data
// directory template (never started by postgres).
func (c *Cluster) BlankPGData() string {
	if c == nil {
		return ""
	}
	return c.blankData
}

// CloneBlankPGData clones the cluster's clean post-initdb data directory into
// dst without running initdb.
func (c *Cluster) CloneBlankPGData(dst string) error {
	if c == nil || strings.TrimSpace(c.blankData) == "" {
		return errors.New("desktest: blank pgdata template is unavailable")
	}
	if !isValidInitDBTemplateDir(c.blankData) {
		return fmt.Errorf("desktest: invalid blank pgdata template %q", c.blankData)
	}
	return clonePGDataDir(c.blankData, dst)
}

// EnsureInitDBTemplate returns a cached clean initdb data directory for binDir
// under cacheRoot (defaulting to UserCacheDir/vernier), creating it once under
// an exclusive advisory flock.
func EnsureInitDBTemplate(ctx context.Context, cacheRoot, binDir string, initFn func(context.Context, string) error) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if initFn == nil {
		return "", errors.New("desktest: initFn is required")
	}
	key, err := initDBTemplateKey(ctx, binDir)
	if err != nil {
		return "", err
	}
	root, err := resolveWarmCacheRoot(cacheRoot)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("create initdb template cache root: %w", err)
	}

	dirName := initDBTemplatePrefix + key
	tplDir := filepath.Join(root, dirName)
	lockPath := filepath.Join(root, dirName+".lock")
	if fi, err := os.Lstat(tplDir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("initdb template path %s must not be a symlink", tplDir)
	}

	lockFile, err := acquireWarmDaemonLock(ctx, lockPath)
	if err != nil {
		return "", fmt.Errorf("lock initdb template %s: %w", dirName, err)
	}
	defer releaseWarmDaemonLock(lockFile)

	if isValidInitDBTemplateDir(tplDir) {
		return tplDir, nil
	}
	if err := removeIfNotSymlink(tplDir); err != nil {
		return "", err
	}
	if err := buildInitDBTemplateLocked(ctx, root, tplDir, initFn); err != nil {
		return "", err
	}
	return tplDir, nil
}

// CloneInitDBTemplate clones a cached initdb data directory for binDir into
// dst, initializing the shared template once if needed.
func CloneInitDBTemplate(ctx context.Context, cacheRoot, binDir, dst string, initFn func(context.Context, string) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	key, err := initDBTemplateKey(ctx, binDir)
	if err != nil {
		return err
	}
	root, err := resolveWarmCacheRoot(cacheRoot)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("create initdb template cache root: %w", err)
	}

	dirName := initDBTemplatePrefix + key
	tplDir := filepath.Join(root, dirName)
	lockPath := filepath.Join(root, dirName+".lock")
	if fi, err := os.Lstat(tplDir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("initdb template path %s must not be a symlink", tplDir)
	}

	lockFile, err := acquireWarmDaemonLock(ctx, lockPath)
	if err != nil {
		return fmt.Errorf("lock initdb template %s: %w", dirName, err)
	}
	defer releaseWarmDaemonLock(lockFile)

	if !isValidInitDBTemplateDir(tplDir) {
		if initFn == nil {
			return errors.New("desktest: initFn is required")
		}
		if err := removeIfNotSymlink(tplDir); err != nil {
			return err
		}
		if err := buildInitDBTemplateLocked(ctx, root, tplDir, initFn); err != nil {
			return err
		}
	}
	if err := clonePGDataDir(tplDir, dst); err != nil {
		_ = os.RemoveAll(dst)
		return err
	}
	return nil
}

func initPGDataFromTemplate(ctx context.Context, binDir, dst string, initFn func(context.Context, string) error) error {
	if initFn == nil {
		return errors.New("desktest: initFn is required")
	}
	if err := CloneInitDBTemplate(ctx, "", binDir, dst, initFn); err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_ = os.RemoveAll(dst)
	return initFn(ctx, dst)
}

func buildInitDBTemplateLocked(ctx context.Context, cacheRoot, tplDir string, initFn func(context.Context, string) error) error {
	stageParent, err := os.MkdirTemp(cacheRoot, ".pgtest-initdb-stage-*")
	if err != nil {
		return fmt.Errorf("create initdb stage dir: %w", err)
	}
	defer os.RemoveAll(stageParent)

	stageData := filepath.Join(stageParent, "pgdata")
	if err := initFn(ctx, stageData); err != nil {
		return err
	}
	if err := os.Chmod(stageData, 0o700); err != nil {
		return err
	}
	if !isValidInitDBTemplateDir(stageData) {
		return fmt.Errorf("initdb produced incomplete template in %s", stageData)
	}
	if err := os.Rename(stageData, tplDir); err != nil {
		return fmt.Errorf("publish initdb template: %w", err)
	}
	return nil
}

func initDBTemplateKey(ctx context.Context, binDir string) (string, error) {
	cleanBin := strings.TrimSpace(binDir)
	if cleanBin == "" {
		return "", errors.New("desktest: empty postgres bin dir")
	}
	cleanBin = filepath.Clean(cleanBin)
	if resolved, err := filepath.EvalSymlinks(cleanBin); err == nil {
		cleanBin = resolved
	}
	version, err := cachedPostgresVersion(ctx, cleanBin)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte("pgtest-initdb-v1\n" + cleanBin + "\n" + version))
	return hex.EncodeToString(sum[:])[:initDBTemplateHashLen], nil
}

func cachedPostgresVersion(ctx context.Context, cleanBin string) (string, error) {
	if cached, ok := pgVersionCache.Load(cleanBin); ok {
		return cached.(string), nil
	}
	pgBin := filepath.Join(cleanBin, "postgres")
	fi, err := os.Stat(pgBin)
	if err != nil || fi.IsDir() {
		return "", fmt.Errorf("desktest: postgres binary unavailable at %s", pgBin)
	}
	out, err := exec.CommandContext(ctx, pgBin, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("desktest: postgres --version failed: %w", err)
	}
	version := strings.TrimSpace(string(out))
	if version == "" {
		return "", errors.New("desktest: empty postgres --version output")
	}
	pgVersionCache.Store(cleanBin, version)
	return version, nil
}

func isValidInitDBTemplateDir(dir string) bool {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if _, err := os.Lstat(filepath.Join(dir, "postmaster.pid")); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	for _, name := range []string{"PG_VERSION", "postgresql.conf"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	for _, name := range []string{"base", "global"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func removeIfNotSymlink(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("desktest: refusing to remove symlink %s", path)
	}
	return os.RemoveAll(path)
}
