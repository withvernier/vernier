package desk

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/gitcheck"
)

const (
	testPGClusterPrefix    = "vrn-pgtest-"
	testPGTemplateProj     = "vrn_tpl_project"
	testPGTemplateDemo     = "vrn_tpl_demo"
	sharedPGReadyProjDBBuf = 6
	sharedPGDropChBuf      = 64
	sharedPGDropWorkers    = 2
)

type sharedPGCluster struct {
	dir          string
	pgData       string
	realBin      string
	shimBin      string
	pgSource     string
	cmd          *exec.Cmd
	cmdDone      chan error
	hasTrgm      bool
	tplMu        sync.Mutex
	dbSeq        atomic.Int64
	shutdownOnce sync.Once
	origVRNPGBin string
	hadVRNPGBin  bool
	trackedFile  string
	bgCtx        context.Context
	bgCancel     context.CancelFunc
	bgWG         sync.WaitGroup
	readyProjDBs chan string
	dropCh       chan string
}

var sharedPG *sharedPGCluster

func TestMain(m *testing.M) {
	flag.Parse()
	// Isolate test git subprocesses from host ~/.gitconfig (e.g. gpgsign, lfs) and disable background auto-backup.
	_ = os.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	_ = os.Setenv("VRN_AUTO_BACKUP", "0")

	if !shouldSkipSharedPGBoot(testing.Short(), os.Getenv) {
		reapStalePGTestClusters("/tmp")
		if cluster, err := ensureSharedPGCluster(); err != nil {
			log.Printf("testmain: shared PG17 unavailable, falling back to per-test PG: %v", err)
		} else if cluster != nil {
			defer watchSharedPGSignals()()
		}
	}

	code := m.Run()
	stopSharedPGCluster()
	os.Exit(code)
}

func startSharedPGCluster() (*sharedPGCluster, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	res, err := resolvePGBinDir(ctx, pgResolveOptions{Mode: PGModeAuto, AllowManagedDownload: false})
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("/tmp", testPGClusterPrefix)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	c := &sharedPGCluster{
		dir:          dir,
		pgData:       filepath.Join(dir, "postgres"),
		realBin:      res.BinDir,
		pgSource:     res.Source,
		trackedFile:  filepath.Join(dir, "tracked-clusters.log"),
		bgCtx:        bgCtx,
		bgCancel:     bgCancel,
		readyProjDBs: make(chan string, sharedPGReadyProjDBBuf),
		dropCh:       make(chan string, sharedPGDropChBuf),
	}
	ok := false
	defer func() {
		if !ok {
			c.shutdown()
		}
	}()

	if err := os.WriteFile(filepath.Join(dir, "owner.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0600); err != nil {
		return nil, err
	}
	if _, err := runPGTool(ctx, c.realBin, "initdb", nil, "-D", c.pgData, "--no-locale", "-E", "UTF8", "-A", "trust", "-U", "ctx_local", "--nosync"); err != nil {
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
	c.startBackgroundWorkers()
	ok = true
	return c, nil
}

func (c *sharedPGCluster) startBackgroundWorkers() {
	c.bgWG.Add(1 + sharedPGDropWorkers)
	go func() {
		defer c.bgWG.Done()
		for {
			if c.bgCtx.Err() != nil {
				return
			}
			dbName, err := c.cloneFromTemplate(c.bgCtx, testPGTemplateProj)
			if err != nil {
				return
			}
			select {
			case c.readyProjDBs <- dbName:
			case <-c.bgCtx.Done():
				return
			}
		}
	}()
	for range sharedPGDropWorkers {
		go func() {
			defer c.bgWG.Done()
			for {
				select {
				case <-c.bgCtx.Done():
					return
				case dbName := <-c.dropCh:
					dropCtx, cancel := context.WithTimeout(c.bgCtx, 5*time.Second)
					_ = c.execAdmin(dropCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
					cancel()
				}
			}
		}()
	}
}

func appendSharedPGConfig(confPath, socketDir string) error {
	f, err := os.OpenFile(confPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	escaped := strings.ReplaceAll(socketDir, "'", "''")
	_, err = fmt.Fprintf(f, "\nlisten_addresses = ''\nunix_socket_directories = '%s'\nunix_socket_permissions = 0700\nmax_connections = 200\nshared_buffers = '64MB'\nfsync = off\nsynchronous_commit = off\nfull_page_writes = off\nautovacuum = off\nwal_level = minimal\nmax_wal_senders = 0\ncheckpoint_timeout = '30min'\njit = off\n", escaped)
	return err
}

func (c *sharedPGCluster) startForegroundPostgres(ctx context.Context) error {
	logPath := filepath.Join(c.dir, "postgres.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	// Run postgres directly in foreground within the same process group (no pg_ctl / setsid).
	cmd := exec.Command(filepath.Join(c.realBin, "postgres"), "-D", c.pgData)
	cmd.Env = pgToolEnv(c.realBin)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start foreground postgres: %w", err)
	}
	c.cmd = cmd
	c.cmdDone = make(chan error, 1)
	_ = os.WriteFile(filepath.Join(c.dir, "postgres.pid"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0600)
	go func() {
		c.cmdDone <- cmd.Wait()
		_ = logFile.Close()
	}()
	return c.waitReady(ctx, logPath)
}

func (c *sharedPGCluster) waitReady(ctx context.Context, logPath string) error {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case err := <-c.cmdDone:
			raw, _ := os.ReadFile(logPath)
			return fmt.Errorf("postgres exited prematurely (%v): %s", err, strings.TrimSpace(string(raw)))
		case <-deadline.C:
			raw, _ := os.ReadFile(logPath)
			return fmt.Errorf("timed out waiting for shared postgres: %s", strings.TrimSpace(string(raw)))
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			conn, err := c.connectAdmin(ctx)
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

func (c *sharedPGCluster) prepareTemplateDBs(ctx context.Context) error {
	if err := c.execAdmin(ctx, "CREATE DATABASE "+testPGTemplateProj); err != nil {
		return fmt.Errorf("create %s: %w", testPGTemplateProj, err)
	}
	projPool, err := c.openPool(ctx, testPGTemplateProj)
	if err != nil {
		return err
	}
	tmpApp := &App{db: projPool}
	_, migErr := tmpApp.migrate(ctx)
	c.hasTrgm = tmpApp.hasTrgm
	projPool.Close()
	if migErr != nil {
		return fmt.Errorf("migrate %s: %w", testPGTemplateProj, migErr)
	}
	if err := c.freezeTemplateDB(ctx, testPGTemplateProj); err != nil {
		return err
	}
	if err := c.execAdmin(ctx, "CREATE DATABASE "+testPGTemplateDemo+" TEMPLATE "+testPGTemplateProj+" STRATEGY FILE_COPY"); err != nil {
		return fmt.Errorf("create %s: %w", testPGTemplateDemo, err)
	}
	demoPool, err := c.openPool(ctx, testPGTemplateDemo)
	if err != nil {
		return err
	}
	demoRepo, err := gitcheck.Demo(ctx, filepath.Join(c.dir, "tpl-demo-git"))
	if err != nil {
		demoPool.Close()
		return fmt.Errorf("init template demo repo: %w", err)
	}
	demoApp := &App{db: demoPool, hasTrgm: c.hasTrgm, repos: map[string]gitcheck.Repository{demoRepo.Key: demoRepo}}
	seedErr := pgx.BeginFunc(ctx, demoPool, func(tx pgx.Tx) error { return demoApp.seed(ctx, tx) })
	demoPool.Close()
	if seedErr != nil {
		return fmt.Errorf("seed %s: %w", testPGTemplateDemo, seedErr)
	}
	return c.freezeTemplateDB(ctx, testPGTemplateDemo)
}

func (c *sharedPGCluster) freezeTemplateDB(ctx context.Context, dbName string) error {
	conn, err := c.connectAdmin(ctx)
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

func (c *sharedPGCluster) installPGToolShim(blankData string) error {
	shimRoot := filepath.Join(c.dir, "shim")
	shimBin := filepath.Join(shimRoot, "bin")
	if err := os.MkdirAll(shimBin, 0700); err != nil {
		return err
	}
	if realLib := filepath.Clean(filepath.Join(filepath.Dir(c.realBin), "lib")); isDir(realLib) {
		_ = os.Symlink(realLib, filepath.Join(shimRoot, "lib"))
	}
	entries, err := os.ReadDir(c.realBin)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if name := entry.Name(); name != "initdb" && name != "pg_ctl" {
			_ = os.Symlink(filepath.Join(c.realBin, name), filepath.Join(shimBin, name))
		}
	}
	if err := os.WriteFile(filepath.Join(shimBin, "initdb"), []byte(buildInitdbShimScript(c.realBin, blankData)), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(shimBin, "pg_ctl"), []byte(buildPGCtlShimScript(c.realBin, c.trackedFile)), 0700); err != nil {
		return err
	}
	c.shimBin = shimBin
	c.origVRNPGBin, c.hadVRNPGBin = os.LookupEnv("VRN_PG_BIN")
	return os.Setenv("VRN_PG_BIN", shimBin)
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func buildInitdbShimScript(realBin, blankData string) string {
	cloneCmd := `cp -R "$BLANK" "$PGDATA"`
	if runtime.GOOS == "darwin" {
		cloneCmd = `cp -cR "$BLANK" "$PGDATA" 2>/dev/null || cp -R "$BLANK" "$PGDATA"`
	}
	return fmt.Sprintf(`#!/bin/sh
set -eu
REAL_BIN=%s; BLANK=%s; PGDATA=''; PREV=''
for arg in "$@"; do
  if [ "$PREV" = "-D" ]; then PGDATA="$arg"; PREV=""; continue; fi
  case "$arg" in -D) PREV="-D" ;; -D*) PGDATA="${arg#-D}" ;; esac
done
if [ -n "$PGDATA" ] && [ -d "$BLANK" ] && [ ! -e "$PGDATA" ]; then
  if %s; then chmod 0700 "$PGDATA"; exit 0; fi
  rm -rf "$PGDATA"
fi
exec "$REAL_BIN/initdb" "$@"
`, shellSingleQuote(realBin), shellSingleQuote(blankData), cloneCmd)
}

func buildPGCtlShimScript(realBin, trackedFile string) string {
	return fmt.Sprintf(`#!/bin/sh
set -eu
REAL_BIN=%s; TRACKED=%s; PGDATA=''; LOGFILE='/dev/null'; ACTION=''; PREV=''
for arg in "$@"; do
  if [ "$PREV" = "-D" ]; then PGDATA="$arg"; PREV=""; continue; fi
  if [ "$PREV" = "-l" ]; then LOGFILE="$arg"; PREV=""; continue; fi
  case "$arg" in
    -D|-l) PREV="$arg" ;;
    -D*) PGDATA="${arg#-D}" ;;
    -l*) LOGFILE="${arg#-l}" ;;
    start|stop|status|restart|reload|init|initdb|promote|kill) ACTION="$arg" ;;
  esac
done
if [ "$ACTION" = "status" ] && [ -n "$PGDATA" ] && [ ! -f "$PGDATA/postmaster.pid" ]; then exit 3; fi
if [ "$ACTION" != "start" ] || [ -z "$PGDATA" ]; then exec "$REAL_BIN/pg_ctl" "$@"; fi
printf '%%s\n' "$PGDATA" >> "$TRACKED"
"$REAL_BIN/postgres" -D "$PGDATA" -c fsync=off -c synchronous_commit=off -c full_page_writes=off -c autovacuum=off -c wal_level=minimal -c max_wal_senders=0 -c checkpoint_timeout=30min -c jit=off </dev/null >>"$LOGFILE" 2>&1 &
PGPID=$!
i=0
while [ "$i" -lt 3000 ]; do
  if ! kill -0 "$PGPID" 2>/dev/null; then tail -n 40 "$LOGFILE" >&2 2>/dev/null || true; exit 1; fi
  if [ -f "$PGDATA/postmaster.pid" ]; then
    pid1=$(sed -n '1p' "$PGDATA/postmaster.pid" 2>/dev/null | tr -d ' \r\n' || true)
    state=$(sed -n '8p' "$PGDATA/postmaster.pid" 2>/dev/null | tr -d ' \r\n' || true)
    if [ "$pid1" = "$PGPID" ] && [ "$state" = "ready" ]; then exit 0; fi
  fi
  sleep 0.01; i=$((i + 1))
done
kill -INT "$PGPID" 2>/dev/null || true
tail -n 40 "$LOGFILE" >&2 2>/dev/null || true
exit 1
`, shellSingleQuote(realBin), shellSingleQuote(trackedFile))
}

func clonePGDataDir(src, dst string) error {
	if runtime.GOOS == "darwin" {
		if _, err := exec.Command("cp", "-cR", src, dst).CombinedOutput(); err == nil {
			return os.Chmod(dst, 0700)
		}
		_ = os.RemoveAll(dst)
	}
	if out, err := exec.Command("cp", "-R", src, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("cp -R %s %s: %w: %s", src, dst, err, strings.TrimSpace(string(out)))
	}
	return os.Chmod(dst, 0700)
}

func stopSharedPGCluster() {
	if sharedPG != nil {
		sharedPG.shutdown()
	}
}

func (c *sharedPGCluster) shutdown() {
	c.shutdownOnce.Do(func() {
		if c.bgCancel != nil {
			c.bgCancel()
		}
		stopTrackedSubClusters(c.trackedFile)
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
		c.bgWG.Wait()
		if c.shimBin != "" {
			if c.hadVRNPGBin {
				_ = os.Setenv("VRN_PG_BIN", c.origVRNPGBin)
			} else {
				_ = os.Unsetenv("VRN_PG_BIN")
			}
		}
		if c.dir != "" {
			_ = os.RemoveAll(c.dir)
		}
	})
}

func (c *sharedPGCluster) connectAdmin(ctx context.Context) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig("user=ctx_local dbname=postgres sslmode=disable port=5432")
	if err != nil {
		return nil, err
	}
	cfg.Host, cfg.Fallbacks, cfg.ConnectTimeout = c.dir, nil, 5*time.Second
	return pgx.ConnectConfig(ctx, cfg)
}

func (c *sharedPGCluster) execAdmin(ctx context.Context, query string) error {
	conn, err := c.connectAdmin(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, query)
	return err
}

func (c *sharedPGCluster) openPool(ctx context.Context, dbName string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(fmt.Sprintf("user=ctx_local dbname=%s sslmode=disable port=5432", dbName))
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks, cfg.MaxConns = c.dir, nil, 5
	cfg.ConnConfig.RuntimeParams = map[string]string{"search_path": "ctx_next,pg_catalog", "statement_timeout": "6000", "jit": "off"}
	return pgxpool.NewWithConfig(ctx, cfg)
}

func (c *sharedPGCluster) cloneFromTemplate(ctx context.Context, templateName string) (string, error) {
	dbName := fmt.Sprintf("vrn_t_%d", c.dbSeq.Add(1))
	stmt := "CREATE DATABASE " + dbName
	if templateName != "" {
		stmt += " TEMPLATE " + templateName + " STRATEGY FILE_COPY"
	}
	c.tplMu.Lock()
	err := c.execAdmin(ctx, stmt)
	c.tplMu.Unlock()
	if err != nil {
		return "", fmt.Errorf("%s: %w", stmt, err)
	}
	return dbName, nil
}

func createSharedTestDB(t *testing.T, templateName string) (string, *pgxpool.Pool) {
	t.Helper()
	dbName, err := sharedPG.cloneFromTemplate(t.Context(), templateName)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := sharedPG.openPool(t.Context(), dbName)
	if err != nil {
		dropCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = sharedPG.execAdmin(dropCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		cancel()
		t.Fatalf("open pool for %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		pool.Close()
		dropCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = sharedPG.execAdmin(dropCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
	})
	return dbName, pool
}

func acquirePrewarmedProjectDB(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	var dbName string
	select {
	case dbName = <-sharedPG.readyProjDBs:
	default:
		var err error
		dbName, err = sharedPG.cloneFromTemplate(t.Context(), testPGTemplateProj)
		if err != nil {
			t.Fatal(err)
		}
	}
	pool, err := sharedPG.openPool(t.Context(), dbName)
	if err != nil {
		select {
		case sharedPG.dropCh <- dbName:
		default:
		}
		t.Fatalf("open pool for %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		pool.Close()
		select {
		case sharedPG.dropCh <- dbName:
		default:
			dropCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = sharedPG.execAdmin(dropCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
			cancel()
		}
	})
	return dbName, pool
}

func openSharedProjectApp(t *testing.T, root, repoPath, branch string) *App {
	t.Helper()
	t.Setenv("VRN_AUTO_BACKUP", "0")
	ctx, startTime := t.Context(), time.Now()
	absRoot, err := prepareDataRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{
		data: filepath.Join(absRoot, "postgres"), authRoot: absRoot,
		bin: sharedPG.realBin, pgSource: sharedPG.pgSource, hasTrgm: sharedPG.hasTrgm,
		repos: map[string]gitcheck.Repository{},
	}
	a.ensureAuth()
	if a.lock, err = os.OpenFile(filepath.Join(absRoot, "desk.lock"), os.O_CREATE|os.O_RDWR, 0600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(a.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = a.lock.Close()
		t.Fatalf("flock %s: %v", absRoot, err)
	}
	if err := a.initIntegrations(ctx, absRoot, repoPath, branch, true); err != nil {
		a.Close()
		t.Fatal(err)
	}
	a.cleanOrphanedWorktreeLocks(startTime)
	_, pool := acquirePrewarmedProjectDB(t)
	a.db = pool
	if err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error { return a.bindProject(ctx, tx, true) }); err != nil {
		a.Close()
		t.Fatal(err)
	}
	if err := a.reconcileMerges(ctx); err != nil {
		a.Close()
		t.Fatal(err)
	}
	a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
	a.warmupInFlight, a.broker = map[string]struct{}{}, newEventBroker(defaultSSEHeartbeat)
	if a.embedder != nil {
		a.triggerHybridWarmup()
	}
	// Registered AFTER acquirePrewarmedProjectDB so LIFO closes app/goroutines before DROP DATABASE.
	t.Cleanup(func() {
		a.StopCoordinatorChief()
		a.StopCoordinatorIntake()
		a.StopCoordinator()
		a.Close()
	})
	return a
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
