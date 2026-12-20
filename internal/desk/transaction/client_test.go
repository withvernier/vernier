package transaction_test

import (
	"context"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
)

var pools harness.PoolRegistry

type card = desktest.Card

type snapshot struct{ desktest.Snapshot }

func (s snapshot) task(t *testing.T, number int64) card {
	t.Helper()
	return s.Snapshot.Task(t, number)
}

type client struct {
	hc      harness.Client
	handler http.Handler
	snapshot
}

func newClient(h http.Handler) client {
	return client{
		hc:      harness.Client{Handler: h, CheckNoScope: true, StrictDiff: true},
		handler: h,
	}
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

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

type mergeFixture struct{ *projectFixture }

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	return &mergeFixture{newProjectFixture(t)}
}

func (f *mergeFixture) accept(t *testing.T, title string) string {
	t.Helper()
	f.hc.Handler = f.handler
	f.hc.Snapshot = f.snapshot.Snapshot
	sha := harness.AcceptMergeReady(t, &f.hc, f.app.repos[f.app.project], f.git, title)
	f.snapshot.Snapshot = f.hc.Snapshot
	return sha
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runReadOnlyGit(t.Context(), dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return strings.TrimSpace(out)
}

func runReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	return harness.RunReadOnlyGit(ctx, dir, args...)
}

func featureProject(t *testing.T, server string) *App {
	t.Helper()
	root, repoDir := harness.PrepareFeatureEnv(t, "ctx-features-", server)
	if err := harness.InitBareMainRepo(root, repoDir); err != nil {
		t.Fatal(err)
	}
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	jiraClient, err := jira.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	authRoot := filepath.Join(root, "desk")
	if err := os.MkdirAll(authRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	b := harness.NewBase(t, &pgSuite, authRoot, repo, jiraClient)
	harness.EnsureSimpleDeskProject(t, b.DB, repo)
	stateQuery = b.StateQuery
	return &App{db: b.DB, project: b.Project, repos: b.Repos, jira: b.Jira, authRoot: b.AuthRoot, h: b}
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	runTestGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	runTestGit(t, root, "switch", "-c", "feat/one")
	f := &projectFixture{
		client: newClient(a.Handler(testHost)),
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return runTestGit(t, root, args...)
		},
	}
	f.read(t)
	return f
}

func requireDeskPostgres(t testing.TB) {
	t.Helper()
	stateQuery = pools.Require(t)
	pools.Queue(t, &pgSuite, desktest.Demo)
}

func Open(ctx context.Context, root, _, _ string) (*App, error) {
	pool, err := pools.PopQueued()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	demo, err := gitcheck.Demo(ctx, filepath.Join(root, "example-git"))
	if err != nil {
		return nil, err
	}
	a := &App{db: pool, repos: map[string]gitcheck.Repository{demo.Key: demo}, authRoot: root}
	a.base().Credentials()
	return a, nil
}

func validEvalScenarioReport(sha, tree string) string {
	return desktest.ValidEvalScenarioReport(sha, tree)
}

func emlFixture(id, headers, body string) string {
	return "Message-ID: <" + id + "@mail.test>\r\nFrom: " +
		mime.QEncoding.Encode("utf-8", "Тест") + " <sender@mail.test>\r\nSubject: " +
		mime.BEncoding.Encode("utf-8", "Выгрузка за май") + "\r\n" + headers + "\r\n" + body
}

func initTempPGPool(t *testing.T, _ string) (*pgxpool.Pool, string) {
	t.Helper()
	return pools.TempPool(t, &pgSuite, desktest.Project)
}

type migrationRunner struct{ db *pgxpool.Pool }

func migrationsFor(a *App) migrationRunner { return migrationRunner{db: a.db} }

func (m migrationRunner) migrateWithTrace(ctx context.Context) ([]*goose.MigrationResult, []string, error) {
	return pools.MigrateTempPool(ctx, m.db)
}

func assertNoSchemaDDLReapplied(t *testing.T, executed []string) {
	t.Helper()
	if name, _, unexpected := harness.UnexpectedSchemaMigration(executed); unexpected || name != "" {
		t.Fatalf("unexpected schema migration %s re-applied on already-migrated DB: %v", name, executed)
	}
}
