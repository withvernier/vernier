// Package desktest owns the PostgreSQL 17 fixtures shared by Desk test binaries.
// It never imports desk. The owner injects the real migration and demo seed functions.
package desktest

import (
	"context"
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
	ClusterPrefix  = "vrn-pgtest-"
	Project        = "vrn_tpl_project"
	Demo           = "vrn_tpl_demo"
	ReadyProjDBBuf = 6
	DropChBuf      = 64
	DropWorkers    = 2
)

type Cluster struct {
	clones       sync.Map // Names created by this client only, including unclaimed prewarmed clones.
	dir          string
	pgData       string
	realBin      string
	shimBin      string
	pgSource     string
	cmd          *exec.Cmd
	cmdDone      chan error
	hasTrgm      bool
	tplMu        sync.Mutex
	pid          int
	owner        *Bootstrap
	workers      sync.Once
	externalStop func()
	shutdownOnce sync.Once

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
		trackedFile: filepath.Join(dir, "tracked-clusters.log"),
		bgCtx:       bgCtx, bgCancel: bgCancel,
		readyProjDBs: make(chan string, ReadyProjDBBuf),
		dropCh:       make(chan string, DropChBuf),
	}
}

func Start(ctx context.Context, b Bootstrap) (*Cluster, error) {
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
	if err := b.InitDB(ctx, c.pgData); err != nil {
		return nil, err
	}
	blankData := filepath.Join(dir, "blank-pgdata")
	if err := clonePGDataDir(c.pgData, blankData); err != nil {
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
	if err := c.installPGToolShim(blankData); err != nil {
		return nil, err
	}
	if err := c.writeManifest(); err != nil {
		return nil, err
	}
	ok = true
	return c, nil
}

func appendSharedPGConfig(confPath, socketDir string) error {
	f, err := os.OpenFile(confPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	escaped := strings.ReplaceAll(socketDir, "'", "''")
	_, err = fmt.Fprintf(f, "\ncluster_name = '%s'\nlisten_addresses = ''\nunix_socket_directories = '%s'\nunix_socket_permissions = 0700\nmax_connections = 200\nshared_buffers = '64MB'\nfsync = off\nsynchronous_commit = off\nfull_page_writes = off\nautovacuum = off\nwal_level = minimal\nmax_wal_senders = 0\ncheckpoint_timeout = '30min'\njit = off\n", filepath.Base(socketDir), escaped)
	return err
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
			if c.externalStop != nil {
				c.externalStop()
			}
			return
		}
		c.owner.StopTracked(c.trackedFile)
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
		if c.dir != "" {
			_ = os.RemoveAll(c.dir)
		}
	})
}
