// Package desktest owns the PostgreSQL 17 fixtures shared by Desk test binaries.
// It never imports desk. The owner injects the real migration and demo seed functions.
package desktest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Bootstrap is supplied only by the owner in desk's test binary.
type Bootstrap struct {
	BinDir, Source string
	Env            []string
	InitDB         func(context.Context, string) error
	Migrate        func(context.Context, *pgxpool.Pool) (bool, error)
	Seed           func(context.Context, *pgxpool.Pool, string, bool) error
	StopTracked    func(string)
}

const (
	ClusterPrefix            = "vrn-pgtest-"
	Project                  = "vrn_tpl_project"
	Demo                     = "vrn_tpl_demo"
	ReadyProjDBBuf           = 6
	DropChBuf                = 64
	DropWorkers              = 2
	orphanMissingOwnerMaxAge = 10 * time.Minute
)

var reapOrphansOnce sync.Once

type Cluster struct {
	clones       sync.Map // Names created by this client only, including unclaimed prewarmed clones.
	dir          string
	pgData       string
	blankData    string
	realBin      string
	shimBin      string
	pgSource     string
	cmd          *exec.Cmd
	cmdDone      chan error
	hasTrgm      bool
	tplMu        sync.Mutex
	adminMu      sync.Mutex
	adminPool    *pgxpool.Pool
	adminClosed  bool
	pid          int
	owner        *Bootstrap
	workers      sync.Once
	externalStop func()
	shutdownOnce sync.Once
	signalFn     func(int, syscall.Signal) error
	removeShm    func(int) error

	trackedFile  string
	bgCtx        context.Context
	bgCancel     context.CancelFunc
	bgWG         sync.WaitGroup
	readyProjDBs chan string
	dropCh       chan string
}

func (c *Cluster) Socket() string         { return c.dir }
func (c *Cluster) PID() int               { return c.pid }
func (c *Cluster) BinDir() string         { return c.realBin }
func (c *Cluster) Source() string         { return c.pgSource }
func (c *Cluster) HasTrgm() bool          { return c.hasTrgm }
func (c *Cluster) ShimBin() string        { return c.shimBin }
func (c *Cluster) Capacities() (int, int) { return cap(c.readyProjDBs), cap(c.dropCh) }

func newCluster(dir string) *Cluster {
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &Cluster{
		dir:         dir,
		pgData:      filepath.Join(dir, "postgres"),
		blankData:   filepath.Join(dir, "blank-pgdata"),
		trackedFile: filepath.Join(dir, "tracked-clusters.log"),
		bgCtx:       bgCtx, bgCancel: bgCancel,
		readyProjDBs: make(chan string, ReadyProjDBBuf),
		dropCh:       make(chan string, DropChBuf),
	}
}

func Start(ctx context.Context, b Bootstrap) (*Cluster, error) {
	reapOrphansOnce.Do(func() {
		ReapOrphanedClusters("/tmp")
		if tmpDir := filepath.Clean(os.TempDir()); tmpDir != "" && tmpDir != "/tmp" {
			if resolved, err := filepath.EvalSymlinks("/tmp"); err != nil || tmpDir != resolved {
				ReapOrphanedClusters(tmpDir)
			}
		}
	})
	dir, err := os.MkdirTemp("/tmp", ClusterPrefix)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	c := newCluster(dir)
	c.owner, c.realBin, c.pgSource = &b, b.BinDir, b.Source
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()

	if err := os.WriteFile(filepath.Join(dir, "owner.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0600); err != nil {
		return nil, err
	}
	if err := initPGDataFromTemplate(ctx, b.BinDir, c.pgData, b.InitDB); err != nil {
		return nil, err
	}
	if err := appendPGConfig(filepath.Join(c.pgData, "postgresql.conf"), "\nmax_locks_per_transaction = 256\n"); err != nil {
		return nil, err
	}
	if err := clonePGDataDir(c.pgData, c.blankData); err != nil {
		return nil, fmt.Errorf("clone blank pgdata: %w", err)
	}
	if err := appendSharedPGConfig(filepath.Join(c.pgData, "postgresql.conf"), dir); err != nil {
		return nil, err
	}
	if err := c.startForegroundPostgres(ctx); err != nil {
		return nil, err
	}
	if err := c.prepareTemplateDBs(ctx); err != nil {
		return nil, err
	}
	if err := c.installPGToolShim(c.blankData); err != nil {
		return nil, err
	}
	if err := c.writeManifest(); err != nil {
		return nil, err
	}
	ok = true
	return c, nil
}

func appendPGConfig(confPath, content string) error {
	f, err := os.OpenFile(confPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(content)
	return err
}

func appendSharedPGConfig(confPath, socketDir string) error {
	escaped := strings.ReplaceAll(socketDir, "'", "''")
	return appendPGConfig(confPath, fmt.Sprintf("\ncluster_name = '%s'\nlisten_addresses = ''\nunix_socket_directories = '%s'\nunix_socket_permissions = 0700\nmax_connections = 200\nshared_buffers = '64MB'\nfsync = off\nsynchronous_commit = off\nfull_page_writes = off\nautovacuum = off\nwal_level = minimal\nmax_wal_senders = 0\ncheckpoint_timeout = '30min'\njit = off\n", filepath.Base(socketDir), escaped))
}

func (c *Cluster) startForegroundPostgres(ctx context.Context) error {
	logPath := filepath.Join(c.dir, "postgres.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	// Run postgres directly in foreground within the same process group (no pg_ctl / setsid).
	cmd := exec.Command(filepath.Join(c.realBin, "postgres"), "-D", c.pgData)
	cmd.Env = c.owner.Env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start foreground postgres: %w", err)
	}
	c.cmd = cmd
	c.pid = cmd.Process.Pid
	c.cmdDone = make(chan error, 1)
	_ = os.WriteFile(filepath.Join(c.dir, "postgres.pid"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0600)
	go func() {
		c.cmdDone <- cmd.Wait()
		_ = logFile.Close()
	}()
	return c.waitReady(ctx, logPath)
}

func (c *Cluster) waitReady(ctx context.Context, logPath string) error {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case err := <-c.cmdDone:
			c.cmd = nil
			raw, _ := os.ReadFile(logPath)
			return fmt.Errorf("postgres exited prematurely (%v): %s", err, strings.TrimSpace(string(raw)))
		case <-deadline.C:
			raw, _ := os.ReadFile(logPath)
			return fmt.Errorf("timed out waiting for shared postgres: %s", strings.TrimSpace(string(raw)))
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			conn, err := c.ConnectAdmin(ctx)
			if err != nil {
				continue
			}
			var one int
			pingErr := conn.QueryRow(ctx, "SELECT 1").Scan(&one)
			_ = conn.Close(ctx)
			if pingErr == nil && one == 1 {
				return nil
			}
		}
	}
}

func (c *Cluster) prepareTemplateDBs(ctx context.Context) error {
	if err := c.execAdmin(ctx, "CREATE DATABASE "+Project); err != nil {
		return fmt.Errorf("create %s: %w", Project, err)
	}
	projPool, err := OpenPool(ctx, c.dir, Project)
	if err != nil {
		return err
	}
	var migErr error
	c.hasTrgm, migErr = c.owner.Migrate(ctx, projPool)
	projPool.Close()
	if migErr != nil {
		return fmt.Errorf("migrate %s: %w", Project, migErr)
	}
	if err := c.freezeTemplateDB(ctx, Project); err != nil {
		return err
	}
	if err := c.execAdmin(ctx, "CREATE DATABASE "+Demo+" TEMPLATE "+Project+" STRATEGY FILE_COPY"); err != nil {
		return fmt.Errorf("create %s: %w", Demo, err)
	}
	demoPool, err := OpenPool(ctx, c.dir, Demo)
	if err != nil {
		return err
	}
	seedErr := c.owner.Seed(ctx, demoPool, filepath.Join(c.dir, "tpl-demo-git"), c.hasTrgm)
	demoPool.Close()
	if seedErr != nil {
		return fmt.Errorf("seed %s: %w", Demo, seedErr)
	}
	return c.freezeTemplateDB(ctx, Demo)
}

func (c *Cluster) freezeTemplateDB(ctx context.Context, dbName string) error {
	conn, err := c.ConnectAdmin(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, _ = conn.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", dbName)
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+dbName+" WITH IS_TEMPLATE true ALLOW_CONNECTIONS false"); err != nil {
		return fmt.Errorf("freeze template %s: %w", dbName, err)
	}
	return nil
}

func (c *Cluster) Close() {
	c.shutdownOnce.Do(func() {
		if c.bgCancel != nil {
			c.bgCancel()
		}
		c.bgWG.Wait()
		if c.owner == nil {
			// Unused prewarmed databases must not survive the package using them.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c.clones.Range(func(key, _ any) bool {
				_ = c.drop(ctx, key.(string))
				return ctx.Err() == nil
			})
			c.closeAdminPool()
			if c.externalStop != nil {
				c.externalStop()
			}
			return
		}
		c.closeAdminPool()
		if c.owner.StopTracked != nil {
			c.owner.StopTracked(c.trackedFile)
		}
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Signal(syscall.SIGINT)
			select {
			case <-c.cmdDone:
			case <-time.After(5 * time.Second):
				_ = c.cmd.Process.Kill()
				select {
				case <-c.cmdDone:
				case <-time.After(2 * time.Second):
				}
			}
		}
		if c.pgData != "" {
			CleanupPostmasterShm(c.pgData, c.signalFn, c.removeShm)
		}
		if c.dir != "" {
			_ = os.RemoveAll(c.dir)
		}
	})
}

// ParsePostmasterShmID extracts the postmaster PID, data directory, and SysV
// shared memory ID from postmaster.pid. PostgreSQL 10-17 stores "<key> <shmid>"
// on line 7 (index 6, LOCK_FILE_LINE_SHMEM_KEY); line 6 (index 5) is checked as
// a fallback when line 6 holds a "<key> <shmid>" pair instead of listen_address.
func ParsePostmasterShmID(raw []byte) (pid int, dataDir string, shmid int, ok bool) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return 0, "", 0, false
	}
	parsedPID, err := strconv.ParseInt(strings.TrimSpace(lines[0]), 10, 32)
	if err != nil || parsedPID <= 1 {
		return 0, "", 0, false
	}
	pid = int(parsedPID)
	dataDir = strings.TrimSpace(lines[1])
	for _, idx := range []int{6, 5} {
		if len(lines) > idx {
			if id, valid := parseShmLine(lines[idx]); valid {
				return pid, dataDir, id, true
			}
		}
	}
	return pid, dataDir, 0, false
}

func parseShmLine(line string) (int, bool) {
	fields := strings.Fields(line)
	if len(fields) != 2 {
		return 0, false
	}
	key, errKey := strconv.ParseInt(fields[0], 10, 64)
	id, errID := strconv.ParseInt(fields[1], 10, 32)
	if errKey != nil || errID != nil || key <= 0 || id < 0 {
		return 0, false
	}
	return int(id), true
}

// RemoveShm releases a SysV shared memory segment via `ipcrm -m`.
func RemoveShm(shmid int) error {
	if shmid < 0 {
		return os.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "ipcrm", "-m", strconv.Itoa(shmid)).Run()
}

// CleanupPostmasterShm reads shmid from pgData/postmaster.pid, verifies that
// the recorded data directory matches pgData and the postmaster PID is dead
// (ESRCH), and releases the SysV shared memory segment before pgData removal.
func CleanupPostmasterShm(pgData string, signalFn func(int, syscall.Signal) error, removeFn func(int) error) bool {
	if pgData == "" {
		return false
	}
	raw, err := readPrivateRegularFile(filepath.Join(pgData, "postmaster.pid"))
	if err != nil {
		return false
	}
	pid, dataDir, shmid, ok := ParsePostmasterShmID(raw)
	if !ok || dataDir == "" || !sameDataDir(pgData, dataDir) {
		return false
	}
	if signalFn == nil {
		signalFn = syscall.Kill
	}
	if !errors.Is(signalFn(pid, 0), syscall.ESRCH) {
		return false
	}
	if removeFn == nil {
		removeFn = RemoveShm
	}
	return removeFn(shmid) == nil
}

func readPrivateRegularFile(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	stat, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 {
		return nil, os.ErrPermission
	}
	return os.ReadFile(path)
}

func sameDataDir(a, b string) bool {
	if a == b {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA == nil && ra == b {
		return true
	}
	if errB == nil && a == rb {
		return true
	}
	return errA == nil && errB == nil && ra == rb
}

// ReapOrphanedClusters scans tmpRoot for vrn-pgtest-* directories whose owner
// process is confirmed dead (ESRCH) or missing owner.pid for >10m, terminates
// any leftover postgres process, cleans SysV shm, and removes the directory.
func ReapOrphanedClusters(tmpRoot string) int {
	if tmpRoot == "" {
		return 0
	}
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		return 0
	}
	now := time.Now()
	reaped := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ClusterPrefix) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		dir := filepath.Join(tmpRoot, name)
		if !isOrphanClusterDir(dir, now) {
			continue
		}
		stopOrphanPostgres(dir)
		CleanupPostmasterShm(filepath.Join(dir, "postgres"), nil, nil)
		CleanupPostmasterShm(filepath.Join(dir, "pgdata"), nil, nil)
		if os.RemoveAll(dir) == nil {
			reaped++
		}
	}
	return reaped
}

func isOrphanClusterDir(dir string, now time.Time) bool {
	ownerPath := filepath.Join(dir, "owner.pid")
	fi, err := os.Lstat(ownerPath)
	if errors.Is(err, os.ErrNotExist) {
		dirInfo, statErr := os.Lstat(dir)
		return statErr == nil && now.Sub(dirInfo.ModTime()) > orphanMissingOwnerMaxAge
	}
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	pid, ok := readFirstLinePID(ownerPath)
	if !ok {
		return now.Sub(fi.ModTime()) > orphanMissingOwnerMaxAge
	}
	if pid == os.Getpid() {
		return false
	}
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func readFirstLinePID(path string) (int, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	line, _, _ := strings.Cut(string(raw), "\n")
	parsed, err := strconv.ParseInt(strings.TrimSpace(line), 10, 32)
	if err != nil || parsed <= 1 {
		return 0, false
	}
	return int(parsed), true
}

func stopOrphanPostgres(dir string) {
	candidates := []string{
		filepath.Join(dir, "postgres", "postmaster.pid"),
		filepath.Join(dir, "pgdata", "postmaster.pid"),
		filepath.Join(dir, "postgres.pid"),
	}
	self := os.Getpid()
	seen := make(map[int]struct{}, len(candidates))
	for _, path := range candidates {
		pid, ok := readFirstLinePID(path)
		if !ok || pid == self {
			continue
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		terminateOrphanPID(pid)
	}
}

func terminateOrphanPID(pid int) {
	if syscall.Kill(pid, 0) != nil {
		return
	}
	steps := []struct {
		sig  syscall.Signal
		wait time.Duration
	}{
		{syscall.SIGINT, 500 * time.Millisecond},
		{syscall.SIGTERM, 500 * time.Millisecond},
		{syscall.SIGKILL, 300 * time.Millisecond},
	}
	for _, step := range steps {
		_ = syscall.Kill(pid, step.sig)
		if waitPIDDead(pid, step.wait) {
			return
		}
	}
}

func waitPIDDead(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}
