package runners_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/desktest/harness"
	"vernier/internal/desk/events"
	runner "vernier/internal/desk/orchestration/runners"
	deskruntime "vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

type (
	Command             = transaction.Command
	Criteria            = transaction.Criteria
	StreamEvent         = events.StreamEvent
	RunnerSession       = runner.RunnerSession
	RunnerLaunchRequest = runner.RunnerLaunchRequest
	RunnersListResponse = runner.RunnersListResponse
)

const (
	testHost                  = desktest.TestHost
	origin                    = desktest.Origin
	operatorSessionCookieName = desktest.OperatorCookieName
	defaultListenPort         = "8791"
)

var stateQuery string

type App struct {
	db      *pgxpool.Pool
	project string
	repos   map[string]gitcheck.Repository
	stream  events.Hub
	runners runner.Manager
	started bool
	lock    *os.File
	h       *harness.Base
}

func (a *App) base() *harness.Base {
	if a.h == nil {
		a.h = &harness.Base{}
	}
	a.h.Sync(a.db, a.project, a.repos, "", stateQuery, nil, &a.stream)
	return a.h
}

func (a *App) OperatorToken() string { return a.base().OperatorToken() }

func (a *App) ShutdownEvents(ctx context.Context) error {
	a.runners.Shutdown(ctx)
	return a.stream.Shutdown(ctx)
}

func (a *App) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = a.ShutdownEvents(ctx)
}

func runners(a *App) *runner.Service {
	b := a.base()
	return &runner.Service{
		Manager:        &a.runners,
		DB:             a.db,
		Project:        a.project,
		Repos:          a.repos,
		DefaultPort:    defaultListenPort,
		CheckNoSecrets: transaction.CheckNoSecrets,
		PublishEvent:   a.stream.Publish,
		RepoForBranch:  b.RepoForBranch,
		Change: func(ctx context.Context, c Command) (int64, error) {
			res, err := a.change(ctx, c)
			return res.Run, err
		},
	}
}

type testRunnerMerges struct{ app *App }

func (testRunnerMerges) TriggerMergePrewarm(string, string) {}
func (d testRunnerMerges) TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish transaction.PairFinishResponse, branch, sha string) (bool, error) {
	return d.app.tryPairAutoMerge(ctx, repo, finish, branch, sha)
}

func (a *App) transactions() *transaction.Services {
	return a.base().Transactions(harness.TxOptions{
		DefaultPolicy: true,
		Merges:        testRunnerMerges{app: a},
	})
}

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	return a.base().Change(ctx, a.transactions(), c, harness.ChangeOptions{})
}

func (a *App) Handler(host string) http.Handler {
	b := a.base()
	creds := b.Credentials()
	r, api := harness.NewHumaRouter("Vernier Runners Test", "", harness.SecurityMiddleware(harness.SecurityOptions{
		Host: host, Creds: creds, Permissive: true,
	}))
	harness.RegisterCoreAPI(api, harness.CoreAPIOptions{
		Base: b, Change: a.change, Idempotent: true,
	})
	deskruntime.RegisterRunnerAPI(api, deskruntime.RunnerHandlers{
		List:   func(task, part string) RunnersListResponse { return runners(a).List(task, part) },
		Launch: runners(a).Launch,
		Stop:   runners(a).Stop,
	}, host)
	a.registerBranchAndPairAPI(api)
	r.Get("/api/events", harness.HandleEvents(nil, &a.stream, ""))
	harness.RegisterRootCookie(r, creds, host)
	return r
}

func doDeskJSON(t *testing.T, h http.Handler, method, path string, body any, configure func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	rdr, err := harness.MarshalJSONBody(body)
	if err != nil {
		t.Fatal(err)
	}
	return harness.SendJSON(h, testHost, method, path, rdr, body != nil, configure)
}

type client struct {
	harness.Client
	handler http.Handler
}

func (c *client) read(t *testing.T) { t.Helper(); c.Handler = c.handler; c.Read(t) }
func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	c.Handler = c.handler
	return c.Post(t, cmd, want)
}

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	repoDir := desktest.InitGitRepo(t)
	desktest.RunGit(t, repoDir, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, repoDir, "switch", "-c", "feat/one")
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	b := harness.NewBase(t, &pgSuite, "", repo, nil)
	harness.EnsureSimpleDeskProject(t, b.DB, repo)
	stateQuery = b.StateQuery
	a := &App{db: b.DB, project: b.Project, repos: b.Repos, h: b}
	t.Cleanup(a.Close)
	h := a.Handler(testHost)
	f := &projectFixture{
		client: client{Client: harness.Client{Handler: h, StrictDiff: true}, handler: h},
		app:    a,
		git: func(args ...string) string {
			t.Helper()
			return desktest.RunGit(t, repoDir, args...)
		},
	}
	f.read(t)
	return f
}

func openSSEStreamWithAuth(t *testing.T, ctx context.Context, rawURL, lastEventID, bearer, actor string) (*http.Response, <-chan sse.Event, <-chan error) {
	t.Helper()
	req, err := harness.BuildSSERequest(ctx, rawURL, lastEventID, bearer, actor)
	if err != nil {
		t.Fatal(err)
	}
	res, err := harness.DoSSERequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		t.Fatalf("GET %s: HTTP %d", rawURL, res.StatusCode)
	}
	ch, done := harness.StreamSSEBody(ctx, res)
	return res, ch, done
}

func nextEventOfType(t *testing.T, ch <-chan sse.Event, wantType string, timeout time.Duration) sse.Event {
	t.Helper()
	ev, closed, timedOut := harness.WaitSSEEvent(ch, wantType, timeout)
	if closed {
		t.Fatalf("SSE stream closed before receiving %q event", wantType)
	}
	if timedOut {
		t.Fatalf("timed out waiting for SSE event %q", wantType)
	}
	return ev
}

func decodeStreamEvent(t *testing.T, raw string) StreamEvent {
	t.Helper()
	ev, err := harness.DecodeStreamEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}
