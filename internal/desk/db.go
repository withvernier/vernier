package desk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofrs/flock"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/events"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/onboarding"
	"vernier/internal/desk/orchestration/branches"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/orchestration/delivery"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/workspace"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
	"vernier/internal/rag"
	"vernier/internal/runtimeconfig"
)

// The local client owns a private cluster. It never uses the team connection string.
type App struct {
	closeOnce        sync.Once
	coordOnce        sync.Once
	coordService     *coordination.Services
	riverState       atomic.Pointer[riverRuntimeState]
	facts            atomic.Pointer[delivery.CompletionFactsStore]
	listenPort       branches.RuntimePort
	prProvider       atomic.Pointer[integrations.ProviderConfig]
	prPush           atomic.Pointer[integrations.PushFunc]
	onboardingProbes onboarding.Probes
	workspace        workspace.Service
	merges           mergeWorker
	embedder         *rag.HTTPEmbedder
	hasTrgm          bool
	retrieval        search.Runtime
	warmupCtx        context.Context
	warmupCancel     context.CancelFunc
	warmupWG         sync.WaitGroup
	warmupMu         sync.Mutex
	warmupInFlight   map[string]struct{}
	jira             deskkit.CommentPublisher
	project          string
	identity         branches.ProjectIdentity
	branches         branches.Mirror
	db               *pgxpool.Pool
	lock             *flock.Flock
	pg               pgops.Server
	started          bool
	repos            map[string]gitcheck.Repository
	notifier         Notifier
	stream           events.Hub
	runners          runnerManager
	auth             auth.Credentials
	authRoot         string
	uiDir            string
	backupSched      *pgops.BackupScheduler
	backupRestoreMu  sync.Mutex
	pluginsMu        sync.Mutex
	plugins          *plugindesk.Runtime
	pluginCfg        *plugindesk.PluginConfig
}

func (a *App) SetUIDir(dir string)    { a.uiDir = strings.TrimSpace(dir) }
func (a *App) SetNotifier(n Notifier) { a.notifier = n }

// Options configures optional database and container runtime overrides when opening Desk.
type Options struct {
	DatabaseURL   string
	DBMaxConns    int
	ContainerMode bool
	RemoteMode    bool
	Plugins       *plugindesk.PluginConfig
	RuntimeConfig *runtimeconfig.Config
}

func Open(ctx context.Context, root, path, branch string) (*App, error) {
	return open(ctx, root, path, branch, false, Options{})
}
func OpenWithOptions(ctx context.Context, root, path, branch string, opts Options) (*App, error) {
	return open(ctx, root, path, branch, false, opts)
}
func OpenProject(ctx context.Context, root, path, branch string) (*App, error) {
	return OpenProjectWithOptions(ctx, root, path, branch, Options{})
}
func OpenProjectWithOptions(ctx context.Context, root, path, branch string, opts Options) (*App, error) {
	if path == "" {
		return nil, errors.New("для проекта нужен -repo")
	}
	return open(ctx, root, path, branch, true, opts)
}

func open(ctx context.Context, root, path, branch string, project bool, opts Options) (*App, error) {
	startTime := time.Now()
	databaseURL := pgops.ResolveDatabaseURL(opts.DatabaseURL)
	if opts.RuntimeConfig != nil {
		databaseURL = pgops.ResolveDatabaseURLFromConfig(opts.DatabaseURL, opts.RuntimeConfig.Database)
	}
	externalDB := databaseURL != ""
	containerMode := opts.ContainerMode || runtimeconfig.IsContainerMode() || (opts.RuntimeConfig != nil && (opts.RuntimeConfig.Server.ContainerMode || opts.RuntimeConfig.RemoteMode()))
	root, err := prepareDataRootWithMode(root, containerMode)
	if err != nil {
		return nil, err
	}
	a := &App{authRoot: root, repos: map[string]gitcheck.Repository{}, pluginCfg: opts.Plugins}
	credentials(a)
	success := false
	defer func() {
		if !success {
			a.Close()
		}
	}()
	if !externalDB {
		a.lock = flock.New(filepath.Join(root, "desk.lock"))
		locked, lockErr := a.lock.TryLock()
		if lockErr != nil {
			a.lock = nil
			return nil, lockErr
		}
		if !locked {
			a.lock = nil
			return nil, errors.New("этот каталог уже используется Vernier")
		}
		a.pg, err = pgops.ResolveServer(ctx, root, project)
		if err != nil {
			return nil, err
		}
		if a.pg.Source != "path" {
			slog.Info(fmt.Sprintf("PostgreSQL runtime: %s (%s)", a.pg.Source, a.pg.BinDir))
		}
	}
	if err = initIntegrations(a, ctx, root, path, branch, project); err != nil {
		return nil, err
	}
	var settings runtimeconfig.Config
	if opts.RuntimeConfig != nil {
		settings = *opts.RuntimeConfig
	} else {
		settings, err = runtimeconfig.LoadForProject(a.project)
		if err != nil {
			return nil, err
		}
	}
	a.embedder, err = rag.HTTPEmbedderFromConfig(settings.RAG, settings.Integrations)
	if err != nil {
		return nil, err
	}
	if err := pgops.PublishMigrationTimeout(os.Getenv("VRN_DESK_STARTUP_DIR"), settings.Startup.MigrationIdleTimeout); err != nil {
		slog.Warn(fmt.Sprintf("Desk: ожидание миграции по умолчанию: %v", err))
	}
	cleanOrphanedWorktreeLocks(a, startTime)
	if !externalDB {
		if err = a.pg.StartContext(ctx, pgops.WriteFileDurable, pgops.LogNonFatalErr); err != nil {
			return nil, err
		}
		a.started = true
	}
	if err = connectAndInitializeDBWithOptions(a, ctx, root, project, databaseURL, opts.DBMaxConns, opts.RemoteMode, settings.Database); err != nil {
		return nil, err
	}
	if err = a.mergeService().ReconcileMerges(ctx); err != nil {
		return nil, err
	}
	if err = reconcileReservedCommands(a, ctx); err != nil {
		return nil, err
	}
	a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
	a.warmupInFlight = map[string]struct{}{}
	a.stream.Ensure()
	if a.embedder != nil {
		searchFor(a).StartWarmup()
	}
	if !externalDB {
		//nolint:contextcheck // Background backup scheduler lifecycle is owned by App.Close, not the open context.
		a.backupSched = pgops.StartBackupScheduler(root, settings.Backup)
	}
	if _, err := os.Stat(filepath.Join(root, plugindesk.StateFilename)); err == nil || a.pluginCfg != nil {
		_, _ = pluginsFor(a)
	}
	if project {
		a.jira = plugindesk.NewCommentPluginPublisher(func() *plugindesk.Runtime { return currentPlugins(a) }, a.jira)
	}
	success = true
	return a, nil
}

func cleanOrphanedWorktreeLocks(a *App, startedBefore time.Time) {
	if len(a.repos) == 0 {
		return
	}
	repoPaths := make([]string, 0, len(a.repos))
	for _, repo := range a.repos {
		if strings.TrimSpace(repo.Path) != "" {
			repoPaths = append(repoPaths, repo.Path)
		}
	}
	if _, err := pgops.CleanOrphanedWorktreeIndexLocks(repoPaths, startedBefore); err != nil {
		slog.Warn(fmt.Sprintf("crash recovery: worktree lock scan warning: %v", err))
	}
}

func prepareDataRoot(root string) (string, error) {
	return prepareDataRootWithMode(root, runtimeconfig.IsContainerMode())
}

func prepareDataRootWithMode(root string, containerMode bool) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	if strings.ContainsAny(root, "\n\r'\\") {
		return "", errors.New("для данных нужен отдельный приватный каталог с правами 0700")
	}
	if containerMode {
		stat, err := os.Stat(root)
		if err != nil {
			return "", err
		}
		if !stat.IsDir() || stat.Mode().Perm()&0007 != 0 {
			return "", errors.New("для данных в контейнерном режиме нужен каталог без прав доступа для всех (0700 или 0770/2770)")
		}
		return root, nil
	}
	stat, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !stat.IsDir() || stat.Mode().Perm()&0077 != 0 {
		return "", errors.New("для данных нужен отдельный приватный каталог с правами 0700")
	}
	return root, nil
}

func initIntegrations(a *App, ctx context.Context, root, path, branch string, project bool) error {
	if project {
		client, err := jira.FromEnv()
		if err != nil {
			return err
		}
		a.jira = deskkit.NormalizeCommentPublisher(client)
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

// reconcileReservedCommands marks any leftover reserved desk_commands as uncertain on startup.
func reconcileReservedCommands(a *App, ctx context.Context) error {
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

const (
	defaultDBStatementTimeoutMS = 6000
	minDBStatementTimeoutMS     = 1000
	maxDBStatementTimeoutMS     = 1<<31 - 1
)

func resolveDBStatementTimeoutMS(dbCfg runtimeconfig.Database) (int, error) {
	if dbCfg.StatementTimeoutMS == 0 {
		return defaultDBStatementTimeoutMS, nil
	}
	if dbCfg.StatementTimeoutMS < minDBStatementTimeoutMS || dbCfg.StatementTimeoutMS > maxDBStatementTimeoutMS {
		return 0, errors.New("database.statement_timeout_ms: ожидается от 1000 до 3600000 мс")
	}
	return dbCfg.StatementTimeoutMS, nil
}

func connectAndInitializeDB(a *App, ctx context.Context, root string, project bool) error {
	return connectAndInitializeDBWithOptions(a, ctx, root, project, "", 0, false, runtimeconfig.Defaults().Database)
}

func connectAndInitializeDBWithOptions(a *App, ctx context.Context, root string, project bool, databaseURL string, maxConns int, remoteMode bool, dbCfg runtimeconfig.Database) error {
	timeoutMS, err := resolveDBStatementTimeoutMS(dbCfg)
	if err != nil {
		return err
	}
	externalDB := strings.TrimSpace(databaseURL) != ""
	if externalDB {
		extOpts := pgops.ExternalDBOptionsFromConfig(dbCfg, remoteMode)
		extOpts.DatabaseURL, extOpts.StatementTimeoutMS = databaseURL, timeoutMS
		if maxConns != 0 {
			extOpts.MaxConns = maxConns
		}
		a.db, _, err = pgops.ConnectExternalPool(ctx, extOpts)
		if err != nil {
			return err
		}
	} else {
		cfg, err := pgxpool.ParseConfig(pgops.LocalDSN)
		if err != nil {
			return err
		}
		resolvedConns, err := pgops.ResolveDBMaxConnsFromConfig(maxConns, dbCfg, false)
		if err != nil {
			return err
		}
		cfg.ConnConfig.Host = root
		cfg.ConnConfig.Fallbacks = nil
		cfg.ConnConfig.RuntimeParams = map[string]string{
			"search_path": "ctx_next,pg_catalog", "statement_timeout": strconv.Itoa(timeoutMS), "jit": "off",
		}
		cfg.MaxConns = resolvedConns
		a.db, err = pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			return err
		}
	}
	exists, err := dbgen.New(a.db).OpsHasDeskMetaTable(ctx)
	if err != nil {
		return err
	}
	if exists {
		err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			return checkVersion(a, ctx, tx)
		})
		if err != nil {
			return err
		}
	}
	if err = ensureSchema(a, ctx, root, exists, externalDB); err != nil {
		return err
	}
	if project {
		return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error { return bindProject(a, ctx, tx, !exists) })
	}
	if !exists {
		return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error { return a.transactions().Seed(ctx, tx) })
	}
	return nil
}

func ensureSchema(a *App, ctx context.Context, root string, exists, externalDB bool) error {
	m := migrationsFor(a)
	if !externalDB {
		return m.migrateOnOpen(ctx, root, exists)
	}
	if !exists {
		return m.applyStartupMigrations(ctx)
	}
	pending, err := m.migrationsPending(ctx)
	if err != nil {
		return err
	}
	if !pending {
		m.ensureTrgm(ctx, newMigrationSession())
		return nil
	}
	return m.applyStartupMigrations(ctx)
}
func checkVersion(a *App, ctx context.Context, tx pgx.Tx) error {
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

// Close stops workers before their database and releases the project lock last.
// Concurrent callers wait for the same shutdown, including after a partial open.
func (a *App) Close() {
	a.closeOnce.Do(func() { closeServices(a) })
}

func closeServices(a *App) {
	// An in-flight handler may look up a detached engine during shutdown.
	// Prevent it from starting replacement workers against a closing database.
	a.coordination().BeginClose()

	a.workspace.Close()
	if a.backupSched != nil {
		a.backupSched.Stop()
		a.backupSched = nil
	}
	a.coordination().StopCoordinatorChief()
	a.coordination().StopCoordinatorIntake()
	a.coordination().StopCoordinator()
	stopHybridWarmup(a)
	a.retrieval.Close()
	a.merges.close()
	a.pluginsMu.Lock()
	pluginRT := a.plugins
	a.plugins = nil
	a.pluginsMu.Unlock()
	if pluginRT != nil {
		pluginCtx, pluginCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = pluginRT.Close(pluginCtx)
		pluginCancel()
	}
	runnerCtx, runnerCancel := context.WithTimeout(context.Background(), 5*time.Second)
	runners(a).Shutdown(runnerCtx)
	runnerCancel()
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = a.stream.Shutdown(shutCtx)
	cancel()
	if a.db != nil {
		a.db.Close()
	}
	if a.started {
		if err := a.pg.Stop(); err != nil {
			slog.Warn(err.Error())
		}
	}
	if a.lock != nil {
		_ = a.lock.Unlock()
	}
}

const (
	SupportedSchemaVersion = pgops.SupportedSchemaVersion
	BackupManifestVersion  = pgops.BackupManifestVersion
	BackupManifestFile     = pgops.BackupManifestFile
	BackupDumpFile         = pgops.BackupDumpFile
)

// These aliases preserve the original manifest format and the CLI's public API.
type (
	BackupManifest       = pgops.BackupManifest
	BackupCreateOptions  = pgops.BackupCreateOptions
	BackupCreateResult   = pgops.BackupCreateResult
	BackupRestoreOptions = pgops.BackupRestoreOptions
	BackupRestoreResult  = pgops.BackupRestoreResult
	BackupPruneResult    = pgops.BackupPruneResult
)

// SanitizeDSN strips passwords and secret URI or libpq parameters.
func SanitizeDSN(raw string) string { return pgops.SanitizeDSN(raw) }

type BackupStatus = pgops.BackupStatus
type SnapshotInfo = pgops.SnapshotInfo
type BackupScheduleConfig = pgops.BackupScheduleConfig

func AutoBackupEnabled() bool { return pgops.AutoBackupEnabled() }
func InspectBackups(ctx context.Context, root string, b runtimeconfig.Backup) (BackupStatus, error) {
	return pgops.InspectBackups(ctx, root, b)
}

func BackupCreate(ctx context.Context, opts BackupCreateOptions) (BackupCreateResult, error) {
	return pgops.BackupCreate(ctx, opts)
}
func BackupVerify(ctx context.Context, backupDir string) (BackupManifest, error) {
	return pgops.BackupVerify(ctx, backupDir)
}
func BackupRestore(ctx context.Context, opts BackupRestoreOptions) (BackupRestoreResult, error) {
	return pgops.BackupRestore(ctx, opts, createTrgmExtensionSQL)
}
func BackupPrune(ctx context.Context, backupsRoot string, keep int) (BackupPruneResult, error) {
	return pgops.BackupPrune(ctx, backupsRoot, keep)
}

// Keep the CLI and embedders on the original Desk API as the runtime moves to pgops.
type (
	PGMode       = pgops.PGMode
	PGResolution = pgops.PGResolution
)

const (
	PGModeAuto    = pgops.PGModeAuto
	PGModeSystem  = pgops.PGModeSystem
	PGModeManaged = pgops.PGModeManaged
)

// ParsePGMode validates a PostgreSQL runtime mode string (empty defaults to auto).
func ParsePGMode(raw string) (PGMode, error) { return pgops.ParsePGMode(raw) }

// PGModeFromEnv parses VRN_PG_MODE (defaults to auto).
func PGModeFromEnv() (PGMode, error) { return pgops.PGModeFromEnv() }

// The caller holds desk.lock and has checked both project and schema version.

type RuntimePortRecord = branches.RuntimePortRecord
type ProjectBranchGetResponse = branches.ProjectBranchGetResponse
type ProjectBranchSwitchRequest = branches.ProjectBranchSwitchRequest
type ProjectBranchSwitchResponse = branches.ProjectBranchSwitchResponse
type ProjectBranchItem = branches.ProjectBranchItem
type ProjectBranchActiveRun = branches.ProjectBranchActiveRun

func CanonicalRepoRoot(path string) string     { return branches.CanonicalRepoRoot(path) }
func RepoRootHash(canonicalRoot string) string { return branches.RepoRootHash(canonicalRoot) }

const HeaderRepoHash = branches.HeaderRepoHash
const defaultListenPort = branches.DefaultListenPort

func branchesFor(a *App) *branches.Service {
	if a == nil {
		return nil
	}
	return &branches.Service{Mirror: &a.branches, DB: a.db, Project: a.project, Repos: a.repos, ListenPortState: &a.listenPort, Identity: &a.identity, Publish: a.stream.Publish}
}
func (a *App) SetListenPort(port string)           { branchesFor(a).SetListenPort(port) }
func (a *App) ListenPort() string                  { return branchesFor(a).ListenPort() }
func (a *App) RegisterRuntimePort(port int) func() { return branchesFor(a).RegisterRuntimePort(port) }
func (a *App) RegisterRuntimePortInDir(dir string, port int) func() {
	return branchesFor(a).RegisterRuntimePortInDir(dir, port)
}

func pluginsFor(a *App) (*plugindesk.Runtime, error) {
	if a == nil {
		return nil, errors.New("desk app unavailable")
	}
	a.pluginsMu.Lock()
	defer a.pluginsMu.Unlock()
	if a.plugins != nil {
		return a.plugins, nil
	}
	repoRoot := ""
	if repo, ok := branchesFor(a).PrimaryRepo(); ok && strings.TrimSpace(repo.Path) != "" {
		repoRoot = strings.TrimSpace(repo.Path)
	} else if repo, ok := a.repos[a.project]; ok {
		repoRoot = strings.TrimSpace(repo.Path)
	}
	creds := credentials(a)
	chatFacade := newAppChatSurfaceFacade(a)
	sourceSink := NewAppSourceSignalSink(a)
	rt, err := plugindesk.OpenRuntimeWithConfig(plugindesk.RuntimeOptions{
		AuthRoot:         a.authRoot,
		RepoRoot:         repoRoot,
		ProjectID:        projectIDForIdentity(a),
		IsRemote:         creds.IsRemote(),
		OperatorToken:    creds.OperatorToken(),
		ChatFacade:       chatFacade,
		SourceSignalSink: sourceSink,
	}, a.pluginCfg)
	if err != nil {
		return nil, err
	}
	rt.SetChatFacade(chatFacade)
	rt.SetSourceSignalSink(sourceSink)
	a.plugins = rt
	return rt, nil
}
