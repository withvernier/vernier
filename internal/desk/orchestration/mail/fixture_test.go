package mail_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/core/action"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/orchestration/mail"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

type (
	Command          = action.Command
	Criteria         = action.Criteria
	QuestionImpact   = action.QuestionImpact
	DecisionUnblocks = mail.DecisionUnblocks
	OptionUnblocks   = mail.OptionUnblocks
	UnblockedTask    = mail.UnblockedTask
	StateSnapshot    = mail.StateSnapshot
)

const (
	testHost                  = desktest.TestHost
	origin                    = desktest.Origin
	operatorSessionCookieName = auth.OperatorSessionCookieName
)

var stateQuery string

type noopPlanWarnings struct{}

func (noopPlanWarnings) ProposalPlanMergeWarnings(action.Command) []openspec.PlanPreflightWarning {
	return nil
}
func (noopPlanWarnings) ApprovedPlanMergeWarnings(context.Context, string, int64) []openspec.PlanPreflightWarning {
	return nil
}
func (noopPlanWarnings) CurrentPlanMergeWarnings(context.Context, string, int64) []openspec.PlanPreflightWarning {
	return nil
}

type App struct {
	db      *pgxpool.Pool
	project string
	repos   map[string]gitcheck.Repository
	auth    auth.Credentials
}

func (a *App) credentials() *auth.Credentials {
	a.auth.EnsureAuth("")
	return &a.auth
}

type testMailBranches struct{ app *App }

func (b testMailBranches) ActiveRepo() (gitcheck.Repository, bool) {
	r, ok := b.app.repos[b.app.project]
	return r, ok
}
func (b testMailBranches) ActiveBranch() string { return "main" }
func (b testMailBranches) RepoForBranch(key, branch string) (gitcheck.Repository, bool) {
	r, ok := b.app.repos[key]
	if ok && branch != "" {
		r.Branch = branch
	}
	return r, ok
}
func (b testMailBranches) LoadActivePolicy() reviewpolicy.RiskPolicy {
	return reviewpolicy.DefaultRiskPolicy()
}

func (a *App) transactions() *transaction.Services {
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, StateQuery: stateQuery,
		BranchResolver: testMailBranches{app: a},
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
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if deskkit.IsUUID(ref) {
			add(ref)
			return
		}
		upper := strings.ToUpper(ref)
		if strings.HasPrefix(upper, "VRN-") {
			if num, err := strconv.Atoi(strings.TrimPrefix(upper, "VRN-")); err == nil && num > 0 {
				n32 := int32(num)
				if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
					add(id)
				}
			}
		}
	}
	add(c.Task)
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "answer":
		if c.ID > 0 {
			if id, err := q.GetMessageTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "request_sync":
		addRef(c.Task)
		for _, ref := range c.Tasks {
			addRef(ref)
		}
		for _, item := range c.SyncItems {
			for _, ref := range item.Tasks {
				addRef(ref)
			}
		}
	case "receive":
		if c.ID > 0 {
			if parent, err := q.SubmitGetReplyParent(ctx, c.ID); err == nil {
				add(parent.TaskID)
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
	cfg := huma.DefaultConfig("Vernier Mail Test", "1.0.0")
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath, cfg.CreateHooks = "", "", "", nil
	api := humachi.New(r, cfg)

	handlers := mail.API[commands.CommandRecord]{
		Revision:          func(ctx context.Context) (int64, error) { return dbgen.New(a.db).GetDeskRev(ctx) },
		AgentActions:      map[string]bool{"receive": true, "ask": true, "critical": true, "plan": true, "start": true, "submit": true},
		HasRequiredChecks: func(action.Criteria) bool { return false },
		Warnings:          func() mail.PlanWarnings { return noopPlanWarnings{} },
		Execute: func(ctx context.Context, actor, id string, payload, body Command) (transaction.Result, error) {
			return commands.ExecuteIdempotent(ctx, &commands.Store{DB: a.db}, actor, "action", id, payload, func() (transaction.Result, bool, error) {
				res, err := a.change(ctx, body)
				return res, false, err
			})
		},
		Lookup: func(ctx context.Context, id string) (commands.CommandRecord, string, error) {
			rec, err := (&commands.Store{DB: a.db}).GetCommandRecord(ctx, id)
			return rec, rec.Actor, err
		},
		State: mail.State{
			Read: func(ctx context.Context) (json.RawMessage, error) {
				var raw json.RawMessage
				err := a.db.QueryRow(ctx, stateQuery).Scan(&raw)
				return raw, err
			},
			FilterAgent:   projection.FilterStateForAgent,
			Priorities:    func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
			MergeWarnings: func(raw json.RawMessage, _ map[string]gitcheck.Repository) (json.RawMessage, error) { return raw, nil },
			Integrations:  func(context.Context, json.RawMessage) []gitcheck.Integration { return nil },
			Policy:        func() reviewpolicy.RiskPolicy { return reviewpolicy.DefaultRiskPolicy() },
			Metadata: func(context.Context) StateSnapshot {
				return StateSnapshot{Project: a.project, Repos: a.repos, BaseBranch: "main", ActiveBranch: "main"}
			},
		},
	}
	handlers.Register(api)
	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		a.credentials().IssueOperatorSessionCookie(w, req, host)
		w.WriteHeader(http.StatusOK)
	})
	return r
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

func attachOperatorSession(req *http.Request, h http.Handler, host string) {
	if ck := operatorCookieForHandler(h, host); ck != nil {
		req.AddCookie(ck)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
}

func postFeature(h http.Handler, cmd Command) *httptest.ResponseRecorder {
	raw, err := json.Marshal(cmd)
	if err != nil {
		panic(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func acceptedAction(t *testing.T, rec *httptest.ResponseRecorder) transaction.Result {
	t.Helper()
	var result transaction.Result
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
		t.Fatalf("action failed: HTTP %d: %s", rec.Code, rec.Body)
	}
	return result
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
	if _, err := pool.Exec(t.Context(), `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, 'main') ON CONFLICT (id) DO UPDATE SET repo=$1, branch='main'`, repo.Key); err != nil {
		if !strings.Contains(err.Error(), "desk_project") {
			t.Fatal(err)
		}
	}
	a := &App{db: pool, project: repo.Key, repos: map[string]gitcheck.Repository{repo.Key: repo}}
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
