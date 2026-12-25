package desk

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
)

type sharedPGCluster = desktest.Cluster

var sharedPG *sharedPGCluster

const (
	testPGTemplateProj     = desktest.Project
	testPGTemplateDemo     = desktest.Demo
	testPGClusterPrefix    = desktest.ClusterPrefix
	sharedPGReadyProjDBBuf = desktest.ReadyProjDBBuf
	sharedPGDropChBuf      = desktest.DropChBuf
	sharedPGDropWorkers    = desktest.DropWorkers
)

func TestMain(m *testing.M) {
	callerEnv := os.Environ()
	_ = os.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	_ = os.Setenv("VRN_AUTO_BACKUP", "0")
	if len(os.Args) > 1 && (os.Args[1] == "--desktest-run" || os.Args[1] == "--desktest-serve") {
		os.Exit(desktest.RunOwner(startSharedPGCluster, os.Args[1:], callerEnv))
	}
	flag.Parse()
	code := m.Run()
	stopSharedPGCluster()
	os.Exit(code)
}

func startSharedPGCluster() (*sharedPGCluster, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if dir := desktest.InheritedSocket(); dir != "" {
		return desktest.Attach(ctx, dir)
	}
	reapStalePGTestClusters("/tmp")
	res, err := pgops.ResolveLocal(ctx)
	if err != nil {
		return nil, err
	}
	return desktest.Start(ctx, desktest.Bootstrap{
		BinDir: res.BinDir, Source: res.Source, Env: pgops.ToolEnv(res.BinDir),
		InitDB: func(ctx context.Context, data string) error {
			return pgops.InitLocal(ctx, res.BinDir, data, true)
		},
		Migrate: func(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
			a := &App{db: pool}
			_, err := migrationsFor(a).migrate(ctx)
			return a.hasTrgm, err
		},
		Seed: func(ctx context.Context, pool *pgxpool.Pool, dir string, trgm bool) error {
			repo, err := gitcheck.Demo(ctx, dir)
			if err != nil {
				return fmt.Errorf("init template demo repo: %w", err)
			}
			a := &App{db: pool, hasTrgm: trgm, repos: map[string]gitcheck.Repository{repo.Key: repo}}
			return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return a.transactions().Seed(ctx, tx) })
		},
		StopTracked: stopTrackedSubClusters,
	})
}

func stopSharedPGCluster() {
	if sharedPG != nil {
		sharedPG.Close()
	}
}

func createSharedTestDB(t *testing.T, template string) (string, *pgxpool.Pool) {
	t.Helper()
	name, pool := sharedPG.Database(t, template)
	cfg := pool.Config().ConnConfig
	if cfg.Host != sharedPG.Socket() {
		t.Fatalf("unexpected test socket %q", cfg.Host)
	}
	if cfg.Database != name || name == template {
		t.Fatalf("test database %q is not an isolated clone of %q", cfg.Database, template)
	}
	return name, pool
}

func acquirePrewarmedProjectDB(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	name, pool := sharedPG.PrewarmedProject(t)
	cfg := pool.Config().ConnConfig
	if cfg.Host != sharedPG.Socket() {
		t.Fatalf("prewarmed pool escaped test socket: %q", cfg.Host)
	}
	if cfg.Database != name || name == testPGTemplateProj {
		t.Fatalf("invalid prewarmed clone %q", cfg.Database)
	}
	return name, pool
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
		pg:       pgops.Server{Root: absRoot, PGResolution: PGResolution{BinDir: sharedPG.BinDir(), Source: sharedPG.Source()}},
		authRoot: absRoot, hasTrgm: sharedPG.HasTrgm(),
		repos: map[string]gitcheck.Repository{},
	}
	credentials(a)
	if a.lock, err = os.OpenFile(filepath.Join(absRoot, "desk.lock"), os.O_CREATE|os.O_RDWR, 0600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(a.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = a.lock.Close()
		t.Fatalf("flock %s: %v", absRoot, err)
	}
	if err := initIntegrations(a, ctx, absRoot, repoPath, branch, true); err != nil {
		a.Close()
		t.Fatal(err)
	}
	cleanOrphanedWorktreeLocks(a, startTime)
	_, pool := acquirePrewarmedProjectDB(t)
	a.db = pool
	if err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error { return bindProject(a, ctx, tx, true) }); err != nil {
		a.Close()
		t.Fatal(err)
	}
	if err := a.mergeService().ReconcileMerges(ctx); err != nil {
		a.Close()
		t.Fatal(err)
	}
	a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
	a.warmupInFlight = map[string]struct{}{}
	a.stream.Ensure()
	if a.embedder != nil {
		searchFor(a).StartWarmup()
	}
	// Registered AFTER acquirePrewarmedProjectDB so LIFO closes app/goroutines before DROP DATABASE.
	t.Cleanup(func() {
		a.coordination().StopCoordinatorChief()
		a.coordination().StopCoordinatorIntake()
		a.coordination().StopCoordinator()
		a.Close()
	})
	return a
}

// requireDeskPostgres gates both shared and private PG fixtures before any
// runtime lookup or initdb. In the full suite a missing cluster is still an error.
func requireDeskPostgres(t testing.TB) {
	t.Helper()
	if shouldSkipSharedPGBoot(testing.Short(), os.Getenv) {
		t.Skip("PostgreSQL integration test disabled by -short or VRN_SKIP_PG_TESTS")
	}
	if _, err := ensureSharedPGCluster(); err != nil {
		t.Fatalf("shared test PostgreSQL: %v", err)
	}
}

func validEvalScenarioReport(sha, tree string) string {
	r := eval.Report{
		Ref: "HEAD", CommitSHA: sha, TreeSHA: tree, Passed: true,
		Checks: []eval.CheckResult{{Command: "go test -race ./...", ExitCode: 0, Passed: true, Output: "ok\tvernier/internal/desk\t0.01s\n"}},
	}
	r.EvidenceSHA256 = eval.ComputeEvidenceSHA256(r)
	return eval.FormatEvalScenarioReport(r)
}
