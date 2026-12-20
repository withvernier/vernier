package runners_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/events"
	runner "vernier/internal/desk/orchestration/runners"
	"vernier/internal/desk/projection"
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
	operatorSessionCookieName = auth.OperatorSessionCookieName
	defaultListenPort         = "8791"
)

var stateQuery string

type App struct {
	db           *pgxpool.Pool
	project      string
	repos        map[string]gitcheck.Repository
	auth         auth.Credentials
	stream       events.Hub
	runners      runner.Manager
	started      bool
	lock         *os.File
	branchMu     sync.RWMutex
	baseBranch   string
	activeBranch string
}

func (a *App) credentials() *auth.Credentials {
	a.auth.EnsureAuth("")
	return &a.auth
}

func (a *App) OperatorToken() string { return a.credentials().OperatorToken() }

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
	return &runner.Service{
		Manager:        &a.runners,
		DB:             a.db,
		Project:        a.project,
		Repos:          a.repos,
		DefaultPort:    defaultListenPort,
		CheckNoSecrets: transaction.CheckNoSecrets,
		PublishEvent:   a.stream.Publish,
		RepoForBranch: func(key, branch string) (gitcheck.Repository, bool) {
			r, ok := a.repos[key]
			if ok && branch != "" {
				r.Branch = branch
			}
			return r, ok
		},
		Change: func(ctx context.Context, c Command) (int64, error) {
			res, err := a.change(ctx, c)
			return res.Run, err
		},
	}
}

type testRunnerTxDeps struct{ app *App }

func (d testRunnerTxDeps) ActiveRepo() (gitcheck.Repository, bool) {
	r, ok := d.app.repos[d.app.project]
	if ok {
		if active := d.app.activeBranchName(); active != "" {
			r.Branch = active
		}
	}
	return r, ok
}
func (d testRunnerTxDeps) ActiveBranch() string { return d.app.activeBranchName() }
func (d testRunnerTxDeps) RepoForBranch(key, branch string) (gitcheck.Repository, bool) {
	r, ok := d.app.repos[key]
	if ok && branch != "" {
		r.Branch = branch
	}
	return r, ok
}
func (d testRunnerTxDeps) LoadActivePolicy() transaction.RiskPolicy {
	return transaction.DefaultRiskPolicy()
}
func (d testRunnerTxDeps) TriggerMergePrewarm(string, string) {}
func (d testRunnerTxDeps) TryPairAutoMerge(ctx context.Context, repo gitcheck.Repository, finish transaction.PairFinishResponse, branch, sha string) (bool, error) {
	return d.app.tryPairAutoMerge(ctx, repo, finish, branch, sha)
}

func (a *App) transactions() *transaction.Services {
	deps := testRunnerTxDeps{app: a}
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, StateQuery: stateQuery,
		BranchResolver: deps,
		Events:         &a.stream,
		Merges:         deps,
	}
}

func (a *App) resolvePreLockTaskIDs(ctx context.Context, c Command) []string {
	var ids []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if deskkit.IsUUID(id) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	q := dbgen.New(a.db)
	add(c.Task)
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "receive":
		if c.ID > 0 {
			if parent, err := q.SubmitGetReplyParent(ctx, c.ID); err == nil {
				add(parent.TaskID)
			}
		}
	}
	if strings.HasPrefix(strings.ToUpper(c.Task), "VRN-") {
		if num, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(c.Task), "VRN-")); err == nil && num > 0 {
			n32 := int32(num)
			if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
				add(id)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

func (a *App) change(ctx context.Context, c Command) (transaction.Result, error) {
	perTask := revision.PerTask(c)
	if perTask && (c.Action == "start" || c.Action == "submit") {
		pf, err := a.transactions().PreflightAction(ctx, c)
		if err != nil {
			return transaction.Result{}, err
		}
		ctx = transaction.WithActionPreflight(ctx, pf)
	}
	var preLockTasks []string
	if !perTask {
		preLockTasks = a.resolvePreLockTaskIDs(ctx, c)
	}
	var (
		result  transaction.Result
		nextRev int64
	)
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		locked, err := revision.Acquire(ctx, tx, c, preLockTasks, a.project)
		if err != nil {
			return err
		}
		var changedTasks []string
		result.Task, err = a.transactions().NewWork(ctx, tx).Apply(c, &result, &changedTasks)
		if err != nil {
			return err
		}
		nextRev, err = locked.Advance(ctx, result.Task, changedTasks)
		return err
	})
	if err == nil {
		result.Rev = nextRev
	}
	return result, err
}

func (a *App) Handler(host string) http.Handler {
	a.credentials()
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			p := a.credentials().ResolvePrincipal(req, host)
			next.ServeHTTP(w, req.WithContext(deskkit.WithPrincipal(req.Context(), p)))
		})
	})
	cfg := huma.DefaultConfig("Vernier Runners Test", "1.0.0")
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath, cfg.CreateHooks = "", "", "", nil
	api := humachi.New(r, cfg)

	huma.Register(api, huma.Operation{
		OperationID: "get-state", Method: http.MethodGet, Path: "/api/state",
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body struct {
			Data  json.RawMessage `json:"data"`
			Scope string          `json:"scope,omitempty"`
		}
	}, error) {
		var raw json.RawMessage
		if err := a.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			filtered, err := projection.FilterStateForAgent(raw)
			if err != nil {
				return nil, deskkit.MapAPIError(err)
			}
			raw = filtered
		}
		out := &struct {
			Body struct {
				Data  json.RawMessage `json:"data"`
				Scope string          `json:"scope,omitempty"`
			}
		}{}
		out.Body.Data = raw
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "post-action", Method: http.MethodPost, Path: "/api/action", SkipValidateBody: true,
	}, func(ctx context.Context, in *struct{ Body Command }) (*struct{ Body transaction.Result }, error) {
		payload := in.Body
		payload.CommandID = ""
		res, err := commands.ExecuteIdempotent(ctx, &commands.Store{DB: a.db}, deskkit.PrincipalFromContext(ctx).CommandActor(), "action", in.Body.CommandID, payload, func() (transaction.Result, bool, error) {
			r, e := a.change(ctx, in.Body)
			return r, false, e
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &struct{ Body transaction.Result }{Body: res}, nil
	})

	deskruntime.RegisterRunnerAPI(api, deskruntime.RunnerHandlers{
		List:   func(task, part string) RunnersListResponse { return runners(a).List(task, part) },
		Launch: runners(a).Launch,
		Stop:   runners(a).Stop,
	}, host)
	a.registerBranchAndPairAPI(api)

	r.Get("/api/events", func(w http.ResponseWriter, req *http.Request) {
		p := deskkit.PrincipalFromContext(req.Context())
		topic := events.SseTopicAgent
		if p.IsOperator() {
			topic = events.SseTopicOperator
		}
		a.stream.Ensure().ServeTopic(w, req, topic)
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		a.credentials().IssueOperatorSessionCookie(w, req, host)
		w.WriteHeader(http.StatusOK)
	})
	return r
}

func doDeskJSON(t *testing.T, h http.Handler, method, path string, body any, configure func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, rdr)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if configure != nil {
		configure(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == operatorSessionCookieName {
			return ck
		}
	}
	return nil
}

type client struct {
	handler http.Handler
	cookie  *http.Cookie
	desktest.Snapshot
}

func (c *client) ensureSession(t *testing.T) {
	t.Helper()
	ck := operatorCookieForHandler(c.handler, testHost)
	if ck == nil {
		t.Fatalf("GET / did not issue %s cookie", operatorSessionCookieName)
	}
	c.cookie = ck
}

func (c *client) read(t *testing.T) {
	t.Helper()
	c.ensureSession(t)
	req := httptest.NewRequest("GET", origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	var view struct {
		Data  desktest.Snapshot
		Scope string
	}
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("state HTTP %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	c.Snapshot = view.Data
}

func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	c.ensureSession(t)
	before := c.Snapshot
	if cmd.Rev == 0 {
		cmd.Rev = before.Rev
	}
	body, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/action", bytes.NewReader(body))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d, want %d: %s", cmd.Action, rec.Code, want, rec.Body)
	}
	c.read(t)
	if want != 200 {
		if diff := cmp.Diff(before, c.Snapshot); diff != "" {
			t.Fatalf("desk state (-want +got):\n%s", diff)
		}
		return ""
	}
	if c.Rev != before.Rev+1 {
		t.Fatalf("%s revision %d after %d", cmd.Action, c.Rev, before.Rev)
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
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	_, pool := pgSuite.Database(t, desktest.Project)
	repoDir := desktest.InitGitRepo(t)
	desktest.RunGit(t, repoDir, "commit", "--allow-empty", "-m", "test: baseline")
	desktest.RunGit(t, repoDir, "switch", "-c", "feat/one")
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, t.Context(), pool, `
		CREATE TABLE IF NOT EXISTS desk_project (
			repo text PRIMARY KEY,
			project_id uuid NOT NULL DEFAULT gen_random_uuid(),
			repository_id uuid NOT NULL DEFAULT gen_random_uuid(),
			base_branch text NOT NULL DEFAULT '',
			active_branch text NOT NULL DEFAULT ''
		)`)
	desktest.MustExec(t, t.Context(), pool,
		`INSERT INTO desk_project (repo, base_branch, active_branch) VALUES ($1, $2, $3)`,
		repo.Key, repo.Branch, repo.Branch)
	a := &App{db: pool, project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
	t.Cleanup(a.Close)
	f := &projectFixture{
		client: client{handler: a.Handler(testHost)},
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Accept", "text/event-stream")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	} else if actor != "" {
		req.Header.Set("X-VRN-Actor", actor)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	hc := &http.Client{Timeout: 0, Transport: &http.Transport{Proxy: nil}}
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		t.Fatalf("GET %s: HTTP %d", rawURL, res.StatusCode)
	}
	ch := make(chan sse.Event, 32)
	done := make(chan error, 1)
	go func() {
		defer close(ch)
		defer close(done)
		for ev, err := range sse.Read(res.Body, nil) {
			if err != nil {
				done <- err
				return
			}
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return res, ch, done
}

func nextEventOfType(t *testing.T, ch <-chan sse.Event, wantType string, timeout time.Duration) sse.Event {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("SSE stream closed before receiving %q event", wantType)
			}
			if wantType == "" || ev.Type == wantType {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for SSE event %q", wantType)
		}
	}
}

func decodeStreamEvent(t *testing.T, raw string) StreamEvent {
	t.Helper()
	var ev StreamEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("invalid StreamEvent JSON %q: %v", raw, err)
	}
	return ev
}
