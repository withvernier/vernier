package desk

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/onboarding"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
	"vernier/internal/rag"
	"vernier/internal/runtimeconfig"
)

// The local client owns a private cluster. It never uses the team connection string.
type App struct {
	onboardingProbes  onboarding.Probes
	previews          workspacePreviews
	merges            mergeWorker
	embedder          *rag.HTTPEmbedder
	hasTrgm           bool
	hybridMu          sync.Mutex
	hybridEmbedBudget time.Duration
	warmupCtx         context.Context
	warmupCancel      context.CancelFunc
	warmupWG          sync.WaitGroup
	warmupMu          sync.Mutex
	warmupInFlight    map[string]struct{}
	jira              *jira.Client
	project           string
	identity          projectIdentity
	branchMu          sync.RWMutex
	branchSwitchMu    sync.Mutex
	baseBranchName    string
	activeBranchName  string
	db                *pgxpool.Pool
	lock              *os.File
	bin, data         string
	pgSource          string
	started           bool
	repos             map[string]gitcheck.Repository
	knowledgeCache    knowledgeCache
	notifier          Notifier
	brokerMu          sync.Mutex
	broker            *eventBroker
	runnerMu          sync.Mutex
	runners           *deskRunnerManager
	authOnce          sync.Once
	authRoot          string
	operatorToken     string
	connectorToken    string
	sessionSecret     []byte
	uiDir             string
	backupSched       *backupScheduler
}

// SetUIDir configures an optional filesystem directory to serve live UI files
// from disk instead of embedded assets.
func (a *App) SetUIDir(dir string) {
	a.uiDir = strings.TrimSpace(dir)
}

// SetNotifier configures an optional asynchronous OS desktop notifier.
func (a *App) SetNotifier(n Notifier) {
	a.notifier = n
}

// SetEmbedder configures an optional dense embedding client for local hybrid search.
func (a *App) SetEmbedder(e *rag.HTTPEmbedder) {
	a.embedder = e
}

// SetHybridEmbedBudget overrides the inline synchronous wait budget for missing chunk embeddings.
func (a *App) SetHybridEmbedBudget(d time.Duration) {
	a.hybridEmbedBudget = d
}

func (a *App) control(name string, args ...string) error {
	ctx, stop := context.WithTimeout(context.Background(), 45*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, filepath.Join(a.bin, name), args...)
	cmd.Env = pgToolEnv(a.bin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w\n%s", name, err, out)
	}
	return nil
}

func Open(ctx context.Context, root, path, branch string) (*App, error) {
	return open(ctx, root, path, branch, false)
}

// OpenProject starts a separate workspace without sample tasks or repositories.
func OpenProject(ctx context.Context, root, path, branch string) (*App, error) {
	if path == "" {
		return nil, errors.New("для проекта нужен -repo")
	}
	return open(ctx, root, path, branch, true)
}

func open(ctx context.Context, root, path, branch string, project bool) (*App, error) {
	startTime := time.Now()
	root, err := prepareDataRoot(root)
	if err != nil {
		return nil, err
	}
	a := &App{data: filepath.Join(root, "postgres"), authRoot: root, repos: map[string]gitcheck.Repository{}}
	a.ensureAuth()
	a.lock, err = os.OpenFile(filepath.Join(root, "desk.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			a.Close()
		}
	}()
	if syscall.Flock(int(a.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil, errors.New("этот каталог уже используется Vernier")
	}
	mode, err := PGModeFromEnv()
	if err != nil {
		return nil, err
	}
	pgRes, err := resolvePGBinDir(ctx, pgResolveOptions{
		DataDir:              a.data,
		Mode:                 mode,
		AllowManagedDownload: !project || mode == PGModeManaged || pgAutoDownloadFromEnv(),
	})
	if err != nil {
		return nil, err
	}
	a.bin, a.pgSource = pgRes.BinDir, pgRes.Source
	if pgRes.Source != "path" {
		log.Printf("PostgreSQL runtime: %s (%s)", pgRes.Source, pgRes.BinDir)
	}
	if err = a.initIntegrations(ctx, root, path, branch, project); err != nil {
		return nil, err
	}
	settings, err := runtimeconfig.LoadForProject(a.project)
	if err != nil {
		return nil, err
	}
	if err := publishMigrationTimeout(os.Getenv("VRN_DESK_STARTUP_DIR"), settings.Startup.MigrationIdleTimeout); err != nil {
		log.Printf("Desk: ожидание миграции по умолчанию: %v", err)
	}
	a.cleanOrphanedWorktreeLocks(startTime)
	if err = a.ensurePostgresRunning(root); err != nil {
		return nil, err
	}
	if err = a.connectAndInitializeDB(ctx, root, project); err != nil {
		return nil, err
	}
	if err = a.reconcileMerges(ctx); err != nil {
		return nil, err
	}
	if err = a.reconcileReservedCommands(ctx); err != nil {
		return nil, err
	}
	a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
	a.warmupInFlight = map[string]struct{}{}
	a.broker = newEventBroker(defaultSSEHeartbeat)
	if a.embedder != nil {
		a.triggerHybridWarmup()
	}
	a.startBackupScheduler(root, settings.Backup)
	success = true
	return a, nil
}

func (a *App) cleanOrphanedWorktreeLocks(startedBefore time.Time) {
	if len(a.repos) == 0 {
		return
	}
	repoPaths := make([]string, 0, len(a.repos))
	for _, repo := range a.repos {
		if strings.TrimSpace(repo.Path) != "" {
			repoPaths = append(repoPaths, repo.Path)
		}
	}
	if _, err := cleanOrphanedWorktreeIndexLocks(repoPaths, startedBefore); err != nil {
		log.Printf("crash recovery: worktree lock scan warning: %v", err)
	}
}

func prepareDataRoot(root string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	stat, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !stat.IsDir() || stat.Mode().Perm()&0077 != 0 || strings.ContainsAny(root, "\n\r'\\") {
		return "", errors.New("для данных нужен отдельный приватный каталог с правами 0700")
	}
	return root, nil
}

func (a *App) initIntegrations(ctx context.Context, root, path, branch string, project bool) error {
	var err error
	a.embedder, err = rag.HTTPEmbedderFromEnv()
	if err != nil {
		return err
	}
	if project {
		a.jira, err = jira.FromEnv()
		if err != nil {
			return err
		}
	}
	if path != "" {
		repo, err := gitcheck.Open(ctx, path, branch)
		if err != nil {
			return err
		}
		a.repos[repo.Key] = repo
		if project {
			a.project = repo.Key
		}
	}
	if !project {
		demo, err := gitcheck.Demo(ctx, filepath.Join(root, "example-git"))
		if err != nil {
			return err
		}
		a.repos[demo.Key] = demo
	}
	return nil
}

func (a *App) ensurePostgresRunning(root string) error {
	if _, err := os.Stat(filepath.Join(a.data, "PG_VERSION")); errors.Is(err, os.ErrNotExist) {
		if err = a.control("initdb", "-D", a.data, "--no-locale", "-E", "UTF8", "-A", "trust", "-U", localPGUser); err != nil {
			return err
		}
		confPath := filepath.Join(a.data, "postgresql.conf")
		rawConf, err := os.ReadFile(confPath)
		if err != nil {
			return err
		}
		extra := postgresInitExtraConf(root, runtime.GOOS)
		if err = WriteFileDurable(confPath, append(rawConf, []byte(extra)...), 0600); err != nil {
			return err
		}
		if err = WriteFileDurable(filepath.Join(root, "desk.v1"), []byte("vernier"), 0600); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(root, "desk.v1")); err != nil {
		return errors.New("неизвестный каталог PostgreSQL")
	}
	if err := syncPostgresRuntimeConf(filepath.Join(a.data, "postgresql.conf"), root, runtime.GOOS); err != nil {
		return err
	}
	pgRunning := a.control("pg_ctl", "-D", a.data, "status") == nil && pgSocketReachableCheckFn(root)
	if !pgRunning {
		if _, err := cleanupStalePostgresLocks(a.data, root); err != nil {
			log.Printf("crash recovery: stale postgres lock cleanup warning: %v", err)
		}
		if err := a.control("pg_ctl", "-D", a.data, "-l", filepath.Join(root, "postgres.log"), "-w", "start"); err != nil {
			return err
		}
	}
	a.started = true
	return nil
}

func postgresInitExtraConf(root, goos string) string {
	walSync := ""
	if goos == "darwin" {
		walSync = "wal_sync_method = 'fsync_writethrough'\n"
	}
	return fmt.Sprintf(
		"\nlisten_addresses = ''\nunix_socket_directories = '%s'\nunix_socket_permissions = 0700\nport = %s\nmax_connections = 14\nshared_buffers = '16MB'\nfsync = on\nfull_page_writes = on\n%s",
		strings.ReplaceAll(root, "'", "''"), localPGPort, walSync,
	)
}

// syncPostgresSocketDir keeps unix_socket_directories aligned with the active data root.
func syncPostgresSocketDir(confPath, root string) error {
	return syncPostgresRuntimeConf(confPath, root, runtime.GOOS)
}

// syncPostgresRuntimeConf keeps unix_socket_directories and crash-durability GUC directives
// aligned in postgresql.conf across restarts and directory moves.
func syncPostgresRuntimeConf(confPath, root, goos string) error {
	raw, err := os.ReadFile(confPath)
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	changed := false
	upsert := func(key, wantLine string) {
		found := false
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, key+" =") || strings.HasPrefix(trimmed, key+"=") {
				found = true
				if trimmed != wantLine {
					lines[i] = wantLine
					changed = true
				}
			}
		}
		if !found {
			lines = append(lines, wantLine)
			changed = true
		}
	}
	upsert("unix_socket_directories", fmt.Sprintf("unix_socket_directories = '%s'", strings.ReplaceAll(root, "'", "''")))
	upsert("fsync", "fsync = on")
	upsert("full_page_writes", "full_page_writes = on")
	if goos == "darwin" {
		upsert("wal_sync_method", "wal_sync_method = 'fsync_writethrough'")
	}
	if !changed {
		return nil
	}
	return WriteFileDurable(confPath, []byte(strings.Join(lines, "\n")), 0600)
}

// reconcileReservedCommands marks any leftover reserved desk_commands as uncertain on startup.
func (a *App) reconcileReservedCommands(ctx context.Context) error {
	if a == nil || a.db == nil {
		return nil
	}
	_, err := crashdb.New(a.db).CrashReconcileAllReservedCommands(ctx, crashdb.CrashReconcileAllReservedCommandsParams{
		NextStatus:     commandStatusUncertain,
		ErrorText:      "Сервер перезапущен до завершения команды. Проверьте состояние перед повтором.",
		ExpectedStatus: commandStatusReserved,
	})
	return err
}

func (a *App) connectAndInitializeDB(ctx context.Context, root string, project bool) error {
	cfg, err := pgxpool.ParseConfig(localPGDSN)
	if err != nil {
		return err
	}
	cfg.ConnConfig.Host = root
	cfg.ConnConfig.Fallbacks = nil
	cfg.ConnConfig.RuntimeParams = map[string]string{"search_path": "ctx_next,pg_catalog", "statement_timeout": "6000", "jit": "off"}
	cfg.MaxConns = 5
	a.db, err = pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	exists, err := dbgen.New(a.db).OpsHasDeskMetaTable(ctx)
	if err != nil {
		return err
	}
	if exists {
		err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			return a.checkVersion(ctx, tx)
		})
		if err != nil {
			return err
		}
	}
	if err = a.migrateOnOpen(ctx, root, exists); err != nil {
		return err
	}
	if project {
		return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error { return a.bindProject(ctx, tx, !exists) })
	}
	if !exists {
		return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error { return a.seed(ctx, tx) })
	}
	return nil
}
func (a *App) checkVersion(ctx context.Context, tx pgx.Tx) error {
	q := dbgen.New(tx)
	bound, err := q.OpsHasDeskProjectTable(ctx)
	if err != nil {
		return err
	}
	var key string
	if bound {
		key, err = q.OpsGetScalarBoundProjectRepo(ctx)
		if err != nil {
			return err
		}
	}
	if key != a.project {
		return errors.New("каталог привязан к другому проекту или режиму. Проверьте -data, -project, -repo и -branch")
	}
	v, err := q.GetDeskSchemaVersion(ctx)
	if err != nil {
		return err
	}
	if int(v) != SupportedSchemaVersion {
		return errors.New("неизвестная версия хранилища")
	}
	return nil
}
func (a *App) Close() {
	a.previews.close()
	a.stopBackupScheduler()
	a.StopCoordinatorChief()
	a.StopCoordinatorIntake()
	a.StopCoordinator()
	a.stopHybridWarmup()
	a.closeRAGRuntime()
	a.merges.close()
	runnerCtx, runnerCancel := context.WithTimeout(context.Background(), 5*time.Second)
	a.shutdownRunners(runnerCtx)
	runnerCancel()
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = a.ShutdownEvents(shutCtx)
	cancel()
	if a.db != nil {
		a.db.Close()
	}
	if a.started {
		if err := a.control("pg_ctl", "-D", a.data, "-w", "-m", "fast", "stop"); err != nil {
			log.Print(err)
		}
	}
	if a.lock != nil {
		a.lock.Close()
	}
}
