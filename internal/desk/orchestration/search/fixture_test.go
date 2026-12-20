package search_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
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

var (
	activeTestMu sync.Mutex
	activeTestT  testing.TB
)

func requireDeskPostgres(t testing.TB) {
	t.Helper()
	desktest.RequirePG(t)
	activeTestMu.Lock()
	activeTestT = t
	activeTestMu.Unlock()
	t.Cleanup(func() {
		activeTestMu.Lock()
		if activeTestT == t {
			activeTestT = nil
		}
		activeTestMu.Unlock()
	})
}

func currentTestTB() testing.TB {
	activeTestMu.Lock()
	defer activeTestMu.Unlock()
	return activeTestT
}

func initTestGitRepo(t *testing.T) string                  { return desktest.InitGitRepo(t) }
func newTempDeskDir(t *testing.T, prefix string) string    { return desktest.TempDeskDir(t, prefix) }
func runDeskTestGit(t *testing.T, dir string, a ...string) string { return desktest.RunGit(t, dir, a...) }

func testSyntheticGitHubPAT() string { return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4" }
func testSyntheticAWSKey() string    { return "AKIA" + "4T7R6Q2M3N5P7K6L" }

func attachOperatorSession(r *http.Request, h http.Handler, host string) {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == auth.OperatorSessionCookieName {
			r.AddCookie(ck)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			return
		}
	}
}

type branchMirror struct {
	app    *App
	mu     sync.RWMutex
	base   string
	active string
}

func (b *branchMirror) SetBranchMirror(base, active string) {
	b.mu.Lock()
	b.base = strings.TrimSpace(base)
	b.active = strings.TrimSpace(active)
	b.mu.Unlock()
}

func (b *branchMirror) primaryRepo() (gitcheck.Repository, bool) {
	if b == nil || b.app == nil {
		return gitcheck.Repository{}, false
	}
	if b.app.project != "" {
		if repo, ok := b.app.repos[b.app.project]; ok {
			return repo, true
		}
	}
	if len(b.app.repos) == 1 {
		for _, repo := range b.app.repos {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

func (b *branchMirror) BaseBranch() string {
	b.mu.RLock()
	base := b.base
	b.mu.RUnlock()
	if base != "" {
		return base
	}
	if repo, ok := b.primaryRepo(); ok {
		return strings.TrimSpace(repo.Branch)
	}
	return ""
}

func (b *branchMirror) ActiveBranch() string {
	b.mu.RLock()
	active := b.active
	b.mu.RUnlock()
	if active != "" {
		return active
	}
	return b.BaseBranch()
}

func (b *branchMirror) ActiveRepo() (gitcheck.Repository, bool) {
	repo, ok := b.primaryRepo()
	if !ok {
		return gitcheck.Repository{}, false
	}
	if active := b.ActiveBranch(); active != "" {
		repo.Branch = active
	}
	return repo, true
}

func (b *branchMirror) RepoForBranch(repoKey, branch string) (gitcheck.Repository, bool) {
	r, ok := b.app.repos[repoKey]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if br := strings.TrimSpace(branch); br != "" {
		r.Branch = br
	}
	return r, true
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
	branchState    branchMirror
	auth           auth.Credentials
	authRoot       string
	stateQuery     string
}

func branchesFor(a *App) *branchMirror {
	a.branchState.app = a
	return &a.branchState
}

func (a *App) OperatorToken() string  { a.auth.EnsureAuth(a.authRoot); return a.auth.OperatorToken() }
func (a *App) ConnectorToken() string { a.auth.EnsureAuth(a.authRoot); return a.auth.ConnectorToken() }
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
	br := branchesFor(a)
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

func commandsFor(a *App) *commands.Store { return &commands.Store{DB: a.db} }

func (a *App) transactions() *transaction.Services {
	br := branchesFor(a)
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, StateQuery: a.stateQuery,
		ActiveRepo: br.ActiveRepo, ActiveBranch: br.ActiveBranch, RepoForBranch: br.RepoForBranch,
		PublishEvent: func(deskkit.StreamEvent) {},
	}
}

func OpenProject(ctx context.Context, root, repoPath, branch string) (*App, error) {
	if repoPath == "" {
		return nil, errors.New("для проекта нужен -repo")
	}
	t := currentTestTB()
	if t == nil {
		return nil, errors.New("requireDeskPostgres must be called before OpenProject")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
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
	sql013 := desktest.ReadDeskSQL(t, "sql/migrations/013_create_desk_project.sql")
	sql014 := desktest.ReadDeskSQL(t, "sql/migrations/014_alter_desk_project_ids.sql")
	sql032 := desktest.ReadDeskSQL(t, "sql/migrations/extra/032_project_branches.sql")
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, sql013); err != nil {
			return err
		}
		if err := dbgen.New(tx).InsertDeskProject(ctx, repo.Key); err != nil {
			return err
		}
		for _, stmt := range []string{sql014, sql032} {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "UPDATE desk_project SET base_branch=$1, active_branch=$1 WHERE repo=$2", repo.Branch, repo.Key)
		return err
	})
	if err != nil {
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
	a.auth.EnsureAuth(root)
	branchesFor(a).SetBranchMirror(repo.Branch, repo.Branch)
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
	handler http.Handler
	desktest.Snapshot
}

func (c *client) read(t *testing.T) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, c.handler, testHost)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	var view struct {
		Data  desktest.Snapshot
		Scope string
	}
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("state HTTP %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	c.Snapshot = view.Data
}

func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	if cmd.Rev == 0 {
		cmd.Rev = c.Rev
	}
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	before := c.Rev
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", strings.NewReader(string(raw)))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	attachOperatorSession(req, c.handler, testHost)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d, want %d: %s", cmd.Action, rec.Code, want, rec.Body)
	}
	c.read(t)
	if want != http.StatusOK {
		return ""
	}
	if c.Rev != before+1 {
		t.Fatalf("%s revision %d after %d", cmd.Action, c.Rev, before)
	}
	var result struct{ Task string }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Task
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
	f := &projectFixture{
		client: client{handler: a.Handler(testHost)},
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
	name, pool := pgSuite.Database(t, desktest.Project)
	return pool, name
}

type searchMigrations struct{ app *App }

func migrationsFor(a *App) searchMigrations { return searchMigrations{app: a} }

func (m searchMigrations) migrateWithTrace(ctx context.Context) ([]any, []string, error) {
	activeTestMu.Lock()
	tb := activeTestT
	activeTestMu.Unlock()
	if tb == nil {
		return nil, nil, nil
	}
	_, trace, err := desktest.MigrateWithTrace(tb, ctx, m.app.db)
	return nil, trace, err
}
