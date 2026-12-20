package search_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

const (
	testHost               = "127.0.0.1:19876"
	origin                 = "http://" + testHost
	maxLocalSearchDocBytes = knowledge.MaxLocalSearchDocBytes

	RoleOperator  = deskkit.RoleOperator
	RoleAgent     = deskkit.RoleAgent
	RoleConnector = deskkit.RoleConnector
	RoleUnknown   = deskkit.RoleUnknown

	ClaimStateUnverified   = knowledge.ClaimStateUnverified
	ClaimStateVerified     = knowledge.ClaimStateVerified
	ClaimStateStaleInput   = knowledge.ClaimStateStaleInput
	ClaimStateContradicted = knowledge.ClaimStateContradicted
)

type (
	PrincipalRole  = deskkit.PrincipalRole
	SearchIssue    = knowledge.SearchIssue
	SearchResponse = knowledge.SearchResponse
	Command        = transaction.Command
	Criteria       = transaction.Criteria
)

var pools harness.PoolRegistry

func requireDeskPostgres(t testing.TB)                            { t.Helper(); pools.Require(t) }
func initTestGitRepo(t *testing.T) string                         { return desktest.InitGitRepo(t) }
func newTempDeskDir(t *testing.T, prefix string) string           { return desktest.TempDeskDir(t, prefix) }
func runDeskTestGit(t *testing.T, dir string, a ...string) string { return desktest.RunGit(t, dir, a...) }
func testSyntheticGitHubPAT() string                              { return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4" }
func testSyntheticAWSKey() string                                 { return "AKIA" + "4T7R6Q2M3N5P7K6L" }

func attachOperatorSession(r *http.Request, h http.Handler, host string) {
	harness.AttachOperatorSession(r, h, host)
}

type App struct {
	closeOnce      sync.Once
	db             *pgxpool.Pool
	project        string
	repos          map[string]gitcheck.Repository
	embedder       *rag.HTTPEmbedder
	hasTrgm        bool
	retrieval      search.Runtime
	warmupCtx      context.Context
	warmupCancel   context.CancelFunc
	warmupWG       sync.WaitGroup
	warmupMu       sync.Mutex
	warmupInFlight map[string]struct{}
	authRoot       string
	stateQuery     string
	h              harness.Base
}

func (a *App) base() *harness.Base {
	a.h.Sync(a.db, a.project, a.repos, a.authRoot, a.stateQuery, nil, nil)
	return &a.h
}

func branchesFor(a *App) *harness.Base { return a.base() }

func (a *App) OperatorToken() string  { return a.base().OperatorToken() }
func (a *App) ConnectorToken() string { return a.base().ConnectorToken() }
func (a *App) SetRAGEmbedder(e rag.Embedder) {
	a.retrieval.RAG(a.db).SetRAGEmbedder(e)
}
func (a *App) SetEmbedder(e *rag.HTTPEmbedder) {
	a.warmupMu.Lock()
	a.embedder = e
	a.warmupMu.Unlock()
}
func (a *App) SetHybridEmbedBudget(d time.Duration) {
	a.warmupMu.Lock()
	a.retrieval.EmbedBudget = d
	a.warmupMu.Unlock()
}
func (a *App) WaitHybridWarmup() { a.warmupWG.Wait() }

func (a *App) Close() {
	a.closeOnce.Do(func() {
		a.warmupMu.Lock()
		if a.warmupCancel != nil {
			a.warmupCancel()
		}
		a.warmupMu.Unlock()
		a.warmupWG.Wait()
		a.retrieval.Close()
	})
}

func (a *App) search() *search.Service {
	br := a.base()
	ss := &knowledge.SearchService{
		Active: br.ActiveRepo, BaseBranch: br.BaseBranch, Cache: &a.retrieval.Cache,
	}
	if a.db != nil {
		a.warmupMu.Lock()
		ss.Hybrid = a.retrieval.Hybrid(a.db, a.embedder, a.hasTrgm, search.Warmup{
			Context: a.warmupCtx, Mu: &a.warmupMu, Workers: &a.warmupWG, InFlight: &a.warmupInFlight,
		})
		a.warmupMu.Unlock()
	}
	service := &search.Service{
		SearchService: ss, DB: a.db, Project: a.project, Repos: a.repos,
		ActiveBranch: br.ActiveBranch, CheckSecrets: transaction.CheckNoSecrets,
	}
	ss.Repo = service.SearchRepo
	return service
}

func claimsFor(a *App) *knowledge.Claims {
	return a.search().Claims(transaction.SyncUUIDPattern.MatchString)
}

func (a *App) transactions() *transaction.Services {
	return a.base().Transactions(harness.TxOptions{DefaultPolicy: true})
}

func OpenProject(ctx context.Context, root, repoPath, branch string) (*App, error) {
	if repoPath == "" {
		return nil, errors.New("для проекта нужен -repo")
	}
	t := pools.CurrentTB()
	if t == nil {
		return nil, errors.New("requireDeskPostgres must be called before OpenProject")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	repo, err := gitcheck.Open(ctx, repoPath, branch)
	if err != nil {
		return nil, err
	}
	emb, err := rag.HTTPEmbedderFromEnv()
	if err != nil {
		return nil, err
	}
	_, pool := pgSuite.Database(t, desktest.Project)
	var hasTrgm bool
	_ = pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm')").Scan(&hasTrgm)
	if _, err := harness.BindProject(ctx, t, pool, repo); err != nil {
		return nil, err
	}
	a := &App{
		db:             pool,
		project:        repo.Key,
		repos:          map[string]gitcheck.Repository{repo.Key: repo},
		embedder:       emb,
		hasTrgm:        hasTrgm,
		warmupInFlight: map[string]struct{}{},
		authRoot:       root,
		stateQuery:     desktest.ReadDeskSQL(t, "state.sql"),
	}
	a.warmupCtx, a.warmupCancel = context.WithCancel(context.Background())
	a.base().Credentials()
	a.base().SetBranchMirror(repo.Branch, repo.Branch)
	t.Cleanup(a.Close)
	return a, nil
}

func featureProject(t *testing.T, _ string) *App {
	t.Helper()
	requireDeskPostgres(t)
	root := desktest.TempDeskDir(t, "ctx-features-")
	t.Setenv("HOME", root)
	t.Setenv("VRN_OV_URL", "")
	repo := filepath.Join(root, "empty")
	cmd := exec.Command("git", "init", "-b", "main", "--template=", repo)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	app, err := OpenProject(t.Context(), filepath.Join(root, "desk"), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	return app
}

type client struct {
	harness.Client
	handler http.Handler
}

func (c *client) read(t *testing.T) {
	t.Helper()
	c.Handler = c.handler
	c.Host = testHost
	c.Read(t)
}
func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	c.Handler = c.handler
	c.Host = testHost
	return c.Post(t, cmd, want)
}

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	desktest.RunGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, root, "switch", "-c", "feat/one")
	h := a.Handler(testHost)
	f := &projectFixture{
		client: client{Client: harness.Client{Handler: h, Host: testHost}, handler: h},
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return desktest.RunGit(t, root, args...)
		},
	}
	f.read(t)
	return f
}

func initTempPGPool(t *testing.T, _ string) (*pgxpool.Pool, string) {
	t.Helper()
	return pools.TempPool(t, &pgSuite, desktest.Project)
}

type searchMigrations struct{ app *App }

func migrationsFor(a *App) searchMigrations { return searchMigrations{app: a} }

func (m searchMigrations) migrateWithTrace(ctx context.Context) ([]any, []string, error) {
	_, trace, err := pools.MigrateTempPool(ctx, m.app.db)
	return nil, trace, err
}
