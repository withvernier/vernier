package intake_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

type (
	Command                 = transaction.Command
	Criteria                = transaction.Criteria
	InputRef                = transaction.InputRef
	SyncRequest             = transaction.SyncRequest
	SearchResponse          = knowledge.SearchResponse
	StreamEvent             = deskkit.StreamEvent
	UniversalSearchHit      = knowledge.UniversalSearchHit
	UniversalSearchResponse = knowledge.UniversalSearchResponse
	telemetryListResponse   = knowledge.TelemetryListResponse
	syncSnapshotResponse    = knowledge.SyncSnapshotResponse
	card                    = desktest.Card
)

type snapshot struct{ desktest.Snapshot }

func (s snapshot) task(t *testing.T, number int64) card {
	t.Helper()
	return s.Snapshot.Task(t, number)
}

const (
	testHost                  = desktest.TestHost
	origin                    = desktest.Origin
	operatorSessionCookieName = desktest.OperatorCookieName
	maxBlobBytes              = knowledge.MaxBlobBytes
	mcpProtocolVersion        = integrations.MCPProtocolVersion
	RoleOperator              = deskkit.RoleOperator
	ZoneConfirmed             = knowledge.ZoneConfirmed
	ZonePrivate               = knowledge.ZonePrivate
	ZoneDerived               = knowledge.ZoneDerived
	ClaimStateUnverified      = knowledge.ClaimStateUnverified
	ClaimStateVerified        = knowledge.ClaimStateVerified
	ClaimStateStaleInput      = knowledge.ClaimStateStaleInput
	ClaimStateContradicted    = knowledge.ClaimStateContradicted
	maxGitFilePreviewBytes    = knowledge.MaxGitFilePreviewBytes
)

var (
	stateQuery      string
	pools           harness.PoolRegistry
	initTestGitRepo = desktest.InitGitRepo
	newTempDeskDir  = desktest.TempDeskDir
)

func testSyntheticGitHubPAT() string {
	return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
}

func testSyntheticPEMKey() string {
	return strings.Join([]string{
		"-----BEGIN " + "RSA PRIVATE KEY-----",
		"MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhgw5n8s9k2l3m4n",
		"-----END " + "RSA PRIVATE KEY-----",
	}, "\n")
}

func requireDeskPostgres(t testing.TB) {
	t.Helper()
	stateQuery = pools.Require(t)
}

func writeAndCommit(t *testing.T, dir string, files map[string]string, msg string) string {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		desktest.RunGit(t, dir, "add", rel)
	}
	desktest.RunGit(t, dir, "commit", "-m", msg)
	return desktest.RunGit(t, dir, "rev-parse", "HEAD")
}

type App struct {
	db       *pgxpool.Pool
	authRoot string
	project  string
	repos    map[string]gitcheck.Repository
	cache    knowledge.Cache
	indexMu  sync.Mutex
	embedMu  sync.RWMutex
	embedder *rag.HTTPEmbedder
	h        *harness.Base
}

func (a *App) base() *harness.Base {
	if a.h == nil {
		a.h = &harness.Base{}
	}
	a.h.Sync(a.db, a.project, a.repos, a.authRoot, stateQuery, nil, nil)
	return a.h
}

func (a *App) Close()                              {}
func (a *App) OperatorToken() string               { return a.base().OperatorToken() }
func (a *App) ConnectorToken() string              { return a.base().ConnectorToken() }
func (a *App) ShutdownEvents(ctx context.Context) error { return a.base().ShutdownEvents(ctx) }

func (a *App) SetEmbedder(emb *rag.HTTPEmbedder) {
	a.embedMu.Lock()
	a.embedder = emb
	a.embedMu.Unlock()
}

func (a *App) currentEmbedder() *rag.HTTPEmbedder {
	a.embedMu.RLock()
	defer a.embedMu.RUnlock()
	return a.embedder
}

func Open(ctx context.Context, root, _, _ string) (*App, error) {
	t := pools.CurrentTB()
	_, pool := pgSuite.Database(t, desktest.Demo)
	return &App{db: pool, authRoot: root, repos: map[string]gitcheck.Repository{}}, nil
}

func OpenProject(ctx context.Context, root, repoDir, branch string) (*App, error) {
	t := pools.CurrentTB()
	_, pool := pgSuite.Database(t, desktest.Project)
	repo, err := gitcheck.Open(ctx, repoDir, branch)
	if err != nil {
		return nil, err
	}
	_, _ = pool.Exec(ctx, `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, $2) ON CONFLICT (id) DO UPDATE SET repo=$1, branch=$2`, repo.Key, branch)
	return &App{db: pool, authRoot: root, project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}, nil
}

func featureProject(t *testing.T, _ string) *App {
	t.Helper()
	root, repoDir := harness.PrepareFeatureEnv(t, "ctx-intake-", "")
	if err := harness.InitBareMainRepo(root, repoDir); err != nil {
		t.Fatal(err)
	}
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	b := harness.NewBase(t, &pgSuite, filepath.Join(root, "desk"), repo, nil)
	stateQuery = b.StateQuery
	_, _ = b.DB.Exec(t.Context(), `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, 'main') ON CONFLICT (id) DO UPDATE SET repo=$1, branch='main'`, repo.Key)
	return &App{db: b.DB, authRoot: b.AuthRoot, project: b.Project, repos: b.Repos, h: b}
}

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	return harness.OperatorCookie(h, host)
}

func attachOperatorSession(req *http.Request, h http.Handler, host string) {
	harness.AttachOperatorSession(req, h, host)
}

func postFeature(h http.Handler, cmd Command) *httptest.ResponseRecorder {
	return harness.PostFeature(h, cmd)
}

func acceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	res, err := harness.DecodeActionResult(rec)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func postSearchAPI(t *testing.T, h http.Handler, path, rawBody string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, origin+path, strings.NewReader(rawBody))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

type client struct {
	hc      harness.Client
	handler http.Handler
	snapshot
}

func newClient(h http.Handler) client {
	return client{hc: harness.Client{Handler: h, StrictDiff: true}, handler: h}
}

func (c *client) read(t *testing.T) {
	t.Helper()
	c.hc.Handler = c.handler
	c.hc.Read(t)
	c.snapshot.Snapshot = c.hc.Snapshot
}

func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	c.hc.Handler = c.handler
	c.hc.Snapshot = c.snapshot.Snapshot
	task := c.hc.Post(t, cmd, want)
	c.snapshot.Snapshot = c.hc.Snapshot
	return task
}

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

type mergeFixture struct{ *projectFixture }

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	repoDir := desktest.InitGitRepo(t)
	desktest.RunGit(t, repoDir, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, repoDir, "switch", "-c", "feat/one")
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	b := harness.NewBase(t, &pgSuite, "", repo, nil)
	stateQuery = b.StateQuery
	_, _ = b.DB.Exec(t.Context(), `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, 'main') ON CONFLICT (id) DO UPDATE SET repo=$1, branch='main'`, repo.Key)
	a := &App{db: b.DB, project: b.Project, repos: b.Repos, h: b}
	f := &projectFixture{
		client: newClient(a.Handler(testHost)),
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return desktest.RunGit(t, repoDir, args...)
		},
	}
	f.read(t)
	return &mergeFixture{f}
}

func (f *mergeFixture) accept(t *testing.T, title string) string {
	t.Helper()
	f.hc.Handler = f.handler
	f.hc.Snapshot = f.snapshot.Snapshot
	sha := harness.AcceptMergeReady(t, &f.hc, f.app.repos[f.app.project], f.git, title)
	f.snapshot.Snapshot = f.hc.Snapshot
	return sha
}
