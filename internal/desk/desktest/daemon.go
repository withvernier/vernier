package desktest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vernier/internal/desk/pgops"
)

const (
	warmDaemonPrefix      = "pgtest-"
	warmDaemonMetaFile    = "daemon.json"
	warmDaemonHashMinLen  = 4
	warmDaemonHashMaxLen  = 64
	warmDaemonHashDirLen  = 16
	warmDaemonLockPollMin = 5 * time.Millisecond
	warmDaemonLockPollMax = 25 * time.Millisecond
)

// WarmDaemonConfig configures EnsureWarmTestDaemon.
type WarmDaemonConfig struct {
	CacheRoot  string
	SchemaHash string
	StartFn    func(ctx context.Context, dir string) (socketDir string, pid int, err error)
	ProbeFn    func(ctx context.Context, socketDir string) error
}

// WarmDaemonHandle describes an active local warm PostgreSQL 17 test daemon.
type WarmDaemonHandle struct {
	Dir       string
	SocketDir string
	PID       int
	Reused    bool

	lockPath string
}

type warmDaemonMetadata struct {
	PID        int       `json:"pid"`
	SocketDir  string    `json:"socket_dir"`
	SchemaHash string    `json:"schema_hash"`
	StartedAt  time.Time `json:"started_at"`
}

// Stop terminates the daemon process, cleans leftover SysV shared memory
// segments, and removes daemon.json.
func (h *WarmDaemonHandle) Stop() error {
	if h == nil {
		return nil
	}
	if h.lockPath != "" {
		if lf, err := acquireWarmDaemonLock(context.Background(), h.lockPath); err == nil {
			defer releaseWarmDaemonLock(lf)
		}
	}
	if h.PID > 1 && h.PID != os.Getpid() && isPIDAlive(h.PID) {
		terminateOrphanPID(h.PID)
	}
	if h.Dir == "" {
		return nil
	}
	CleanupPostmasterShm(filepath.Join(h.Dir, "postgres"), nil, nil)
	CleanupPostmasterShm(filepath.Join(h.Dir, "pgdata"), nil, nil)
	if err := os.Remove(filepath.Join(h.Dir, warmDaemonMetaFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// EnsureWarmTestDaemon attaches to an existing healthy local warm PG17 test
// daemon for cfg.SchemaHash, or serializes via an exclusive advisory flock to
// bootstrap one in <cacheRoot>/pgtest-<hash>/.
func EnsureWarmTestDaemon(ctx context.Context, cfg WarmDaemonConfig) (*WarmDaemonHandle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hash, err := validateSchemaHash(cfg.SchemaHash)
	if err != nil {
		return nil, err
	}
	cacheRoot, err := resolveWarmCacheRoot(cfg.CacheRoot)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create warm daemon cache root: %w", err)
	}

	dirName := warmDaemonPrefix + hash[:min(len(hash), warmDaemonHashDirLen)]
	dir := filepath.Join(cacheRoot, dirName)
	lockPath := filepath.Join(cacheRoot, dirName+".lock")
	if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("warm daemon path %s must not be a symlink", dir)
	}

	lockFile, err := acquireWarmDaemonLock(ctx, lockPath)
	if err != nil {
		return nil, fmt.Errorf("lock warm daemon %s: %w", dirName, err)
	}
	defer releaseWarmDaemonLock(lockFile)

	meta, metaErr := readWarmDaemonMetadata(filepath.Join(dir, warmDaemonMetaFile))
	if metaErr == nil && meta.SchemaHash == hash && isPIDAlive(meta.PID) && isWarmSocketHealthy(ctx, meta.SocketDir, cfg) {
		return &WarmDaemonHandle{Dir: dir, SocketDir: meta.SocketDir, PID: meta.PID, Reused: true, lockPath: lockPath}, nil
	}

	cleanupStaleWarmDaemonDir(dir, meta, metaErr == nil)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create warm daemon dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("chmod warm daemon dir: %w", err)
	}

	startFn := cfg.StartFn
	if startFn == nil {
		startFn = defaultStartWarmPG17
	}
	socketDir, pid, err := startFn(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("start warm daemon: %w", err)
	}
	if strings.TrimSpace(socketDir) == "" || pid <= 1 {
		return nil, fmt.Errorf("warm daemon starter returned invalid result (socket=%q, pid=%d)", socketDir, pid)
	}

	newMeta := warmDaemonMetadata{PID: pid, SocketDir: socketDir, SchemaHash: hash, StartedAt: time.Now().UTC()}
	if err := writeWarmDaemonMetadataAtomic(dir, newMeta); err != nil {
		if pid != os.Getpid() && isPIDAlive(pid) {
			terminateOrphanPID(pid)
		}
		return nil, fmt.Errorf("write warm daemon metadata: %w", err)
	}
	return &WarmDaemonHandle{Dir: dir, SocketDir: socketDir, PID: pid, Reused: false, lockPath: lockPath}, nil
}

// PruneStaleWarmDaemons stops and removes pgtest-* directories under cacheRoot
// whose schema_hash differs from keepHash or whose daemon PID is dead (ESRCH).
func PruneStaleWarmDaemons(cacheRoot string, keepHash string) int {
	root, err := resolveWarmCacheRoot(cacheRoot)
	if err != nil {
		return 0
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	pruned := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, warmDaemonPrefix) || strings.HasSuffix(name, ".lock") || entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		if pruneOneWarmDaemonDir(root, name, keepHash) {
			pruned++
		}
	}
	return pruned
}

func pruneOneWarmDaemonDir(root, name, keepHash string) bool {
	lockPath := filepath.Join(root, name+".lock")
	lockFile, err := acquireWarmDaemonLock(nil, lockPath)
	if err != nil {
		return false
	}
	defer releaseWarmDaemonLock(lockFile)

	dir := filepath.Join(root, name)
	meta, err := readWarmDaemonMetadata(filepath.Join(dir, warmDaemonMetaFile))
	if err == nil && keepHash != "" && meta.SchemaHash == keepHash && isPIDAlive(meta.PID) {
		return false
	}
	cleanupStaleWarmDaemonDir(dir, meta, err == nil)
	if _, statErr := os.Lstat(dir); errors.Is(statErr, os.ErrNotExist) {
		_ = os.Remove(lockPath)
		return true
	}
	return false
}

func validateSchemaHash(raw string) (string, error) {
	if len(raw) < warmDaemonHashMinLen || len(raw) > warmDaemonHashMaxLen {
		return "", fmt.Errorf("invalid schema hash %q: length must be in [%d, %d]", raw, warmDaemonHashMinLen, warmDaemonHashMaxLen)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return "", fmt.Errorf("invalid schema hash %q: only [a-z0-9_-] allowed", raw)
		}
	}
	return raw, nil
}

func resolveWarmCacheRoot(cacheRoot string) (string, error) {
	if strings.TrimSpace(cacheRoot) != "" {
		return filepath.Clean(cacheRoot), nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("resolve user cache dir: %w", err)
	}
	return filepath.Join(base, "vernier"), nil
}

func acquireWarmDaemonLock(ctx context.Context, lockPath string) (*os.File, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for backoff := warmDaemonLockPollMin; ; backoff = min(backoff*2, warmDaemonLockPollMax) {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if ctx == nil || (!errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR)) {
			_ = f.Close()
			return nil, err
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func releaseWarmDaemonLock(f *os.File) {
	if f != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}

func isPIDAlive(pid int) bool { return pid > 1 && syscall.Kill(pid, 0) == nil }

func readWarmDaemonMetadata(path string) (warmDaemonMetadata, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return warmDaemonMetadata{}, err
	}
	if !fi.Mode().IsRegular() {
		return warmDaemonMetadata{}, os.ErrInvalid
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return warmDaemonMetadata{}, err
	}
	var meta warmDaemonMetadata
	return meta, json.Unmarshal(raw, &meta)
}

func writeWarmDaemonMetadataAtomic(dir string, meta warmDaemonMetadata) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".daemon-*.json.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	writeErr := tmp.Chmod(0o600)
	if writeErr == nil {
		_, writeErr = tmp.Write(raw)
	}
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err = errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, warmDaemonMetaFile)); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func isWarmSocketHealthy(ctx context.Context, socketDir string, cfg WarmDaemonConfig) bool {
	fi, err := os.Stat(strings.TrimSpace(socketDir))
	if err != nil || !fi.IsDir() {
		return false
	}
	if cfg.ProbeFn != nil {
		return cfg.ProbeFn(ctx, socketDir) == nil
	}
	sockPath := filepath.Join(socketDir, ".s.PGSQL.5432")
	if sfi, err := os.Lstat(sockPath); err == nil && sfi.Mode()&os.ModeSocket != 0 {
		conn, dialErr := (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext(ctx, "unix", sockPath)
		if dialErr != nil {
			return false
		}
		_ = conn.Close()
		return true
	}
	return cfg.StartFn != nil
}

func cleanupStaleWarmDaemonDir(dir string, meta warmDaemonMetadata, hasMeta bool) {
	if hasMeta && meta.PID > 1 && meta.PID != os.Getpid() && isPIDAlive(meta.PID) {
		terminateOrphanPID(meta.PID)
	}
	stopOrphanPostgres(dir)
	CleanupPostmasterShm(filepath.Join(dir, "postgres"), nil, nil)
	CleanupPostmasterShm(filepath.Join(dir, "pgdata"), nil, nil)
	_ = os.RemoveAll(dir)
}

func defaultStartWarmPG17(ctx context.Context, dir string) (string, int, error) {
	srv, err := pgops.ResolveServer(ctx, dir, false)
	if err != nil {
		return "", 0, fmt.Errorf("resolve pg17 binary: %w", err)
	}
	pgData := filepath.Join(dir, "postgres")
	if err := pgops.InitLocal(ctx, srv.BinDir, pgData, true); err != nil {
		return "", 0, fmt.Errorf("initdb: %w", err)
	}
	confPath := filepath.Join(pgData, "postgresql.conf")
	if err := appendPGConfig(confPath, "\nmax_locks_per_transaction = 256\n"); err != nil {
		return "", 0, err
	}
	if err := appendSharedPGConfig(confPath, dir); err != nil {
		return "", 0, err
	}

	logPath := filepath.Join(dir, "postgres.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, err
	}
	cmd := exec.Command(filepath.Join(srv.BinDir, "postgres"), "-D", pgData)
	cmd.Env, cmd.Stdout, cmd.Stderr = pgops.ToolEnv(srv.BinDir), logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return "", 0, fmt.Errorf("start warm postgres: %w", err)
	}
	_ = logFile.Close()
	pid := cmd.Process.Pid
	_ = os.WriteFile(filepath.Join(dir, "postgres.pid"), []byte(strconv.Itoa(pid)+"\n"), 0o600)

	if err := waitWarmPGReady(ctx, dir, pid, logPath); err != nil {
		terminateOrphanPID(pid)
		_, _ = syscall.Wait4(pid, nil, syscall.WNOHANG, nil)
		CleanupPostmasterShm(pgData, nil, nil)
		return "", 0, err
	}
	_ = cmd.Process.Release()
	return dir, pid, nil
}

func waitWarmPGReady(ctx context.Context, dir string, pid int, logPath string) error {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	sockPath := filepath.Join(dir, ".s.PGSQL.5432")
	for {
		select {
		case <-deadline.C:
			raw, _ := os.ReadFile(logPath)
			return fmt.Errorf("timed out waiting for warm postgres: %s", strings.TrimSpace(string(raw)))
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			var ws syscall.WaitStatus
			if wpid, _ := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); wpid == pid {
				raw, _ := os.ReadFile(logPath)
				return fmt.Errorf("warm postgres exited prematurely (status=%d): %s", ws.ExitStatus(), strings.TrimSpace(string(raw)))
			}
			if conn, err := (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(ctx, "unix", sockPath); err == nil {
				_ = conn.Close()
				return nil
			}
		}
	}
}
