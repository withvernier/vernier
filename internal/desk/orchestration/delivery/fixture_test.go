package delivery_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/events"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/orchestration/delivery"
	"vernier/internal/desk/projection"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
)

type (
	Command  = transaction.Command
	Criteria = transaction.Criteria
)

const (
	testHost                  = desktest.TestHost
	origin                    = desktest.Origin
	operatorSessionCookieName = auth.OperatorSessionCookieName
)

var (
	mustExec   = desktest.MustExec
	stateQuery string
	prMergeMu  sync.Mutex
	poolTBs    sync.Map
)

type App struct {
	db           *pgxpool.Pool
	authRoot     string
	project      string
	repos        map[string]gitcheck.Repository
	jira         *jira.Client
	auth         auth.Credentials
	stream       events.Hub
	facts        atomic.Pointer[delivery.CompletionFactsStore]
	prPush       atomic.Pointer[integrations.PushFunc]
	prProvider   atomic.Pointer[integrations.ProviderConfig]
	indexMu      sync.Mutex
	branchMu     sync.RWMutex
	baseBranch   string
	activeBranch string
}

func (a *App) credentials() *auth.Credentials {
	a.auth.EnsureAuth(a.authRoot)
	return &a.auth
}

func (a *App) OperatorToken() string  { return a.credentials().OperatorToken() }
func (a *App) ConnectorToken() string { return a.credentials().ConnectorToken() }
func (a *App) Close()                 {}

type migrationRunner struct {
	db *pgxpool.Pool
	t  testing.TB
}

func migrationsFor(a *App) migrationRunner {
	var tb testing.TB
	if v, ok := poolTBs.Load(a.db); ok {
		tb = v.(testing.TB)
	}
	return migrationRunner{db: a.db, t: tb}
}

func (m migrationRunner) migrateWithTrace(ctx context.Context) ([]*goose.MigrationResult, []string, error) {
	return desktest.MigrateWithTrace(m.t, ctx, m.db)
}

func initTempPGPool(t *testing.T, prefix string) (*pgxpool.Pool, string) {
	t.Helper()
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	name, pool := pgSuite.Database(t, desktest.Project)
	if prefix == "ctx-pr-mig033-" {
		mustExec(t, t.Context(), pool, "DROP TABLE IF EXISTS ctx_next.pr_delivery_tasks")
		mustExec(t, t.Context(), pool, "DELETE FROM ctx_next.desk_extra_migrations WHERE version_id = 33")
	}
	poolTBs.Store(pool, t)
	t.Cleanup(func() { poolTBs.Delete(pool) })
	return pool, name
}

type branchMirrorHandle struct{ app *App }

func branchesFor(a *App) branchMirrorHandle { return branchMirrorHandle{app: a} }

func (b branchMirrorHandle) SetBranchMirror(base, active string) {
	b.app.branchMu.Lock()
	b.app.baseBranch = strings.TrimSpace(base)
	b.app.activeBranch = strings.TrimSpace(active)
	b.app.branchMu.Unlock()
}

func (a *App) baseBranchName() string {
	a.branchMu.RLock()
	b := a.baseBranch
	a.branchMu.RUnlock()
	if b != "" {
		return b
	}
	if r, ok := a.repos[a.project]; ok && r.Branch != "" {
		return r.Branch
	}
	return "main"
}

func (a *App) activeBranchName() string {
	a.branchMu.RLock()
	b := a.activeBranch
	a.branchMu.RUnlock()
	if b != "" {
		return b
	}
	return a.baseBranchName()
}

type testDeliveryBranches struct{ app *App }

func (b testDeliveryBranches) ActiveRepo() (gitcheck.Repository, bool) {
	r, ok := b.app.repos[b.app.project]
	return r, ok
}
func (b testDeliveryBranches) ActiveBranch() string {
	if r, ok := b.app.repos[b.app.project]; ok && r.Branch != "" {
		return r.Branch
	}
	return "main"
}
func (b testDeliveryBranches) RepoForBranch(key, branch string) (gitcheck.Repository, bool) {
	r, ok := b.app.repos[key]
	if ok && branch != "" {
		r.Branch = branch
	}
	return r, ok
}
func (b testDeliveryBranches) LoadActivePolicy() transaction.RiskPolicy {
	return transaction.DefaultRiskPolicy()
}

func (a *App) transactions() *transaction.Services {
	return &transaction.Services{
		DB: a.db, Project: a.project, Repos: a.repos, Jira: a.jira, StateQuery: stateQuery,
		BranchResolver: testDeliveryBranches{app: a},
		Events:         &a.stream,
	}
}

func deliveryFor(a *App) *delivery.Service {
	return &delivery.Service{
		DB: a.db, Project: a.project, Repos: a.repos, Jira: a.jira, StateQuery: stateQuery,
		Facts: &a.facts, NewWork: a.transactions().NewWork, Publish: a.stream.Publish,
		BaseBranch: a.baseBranchName, ResolveSearchFact: a.resolveSearchFact,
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
	if err == nil && result.Delivery == "pending" {
		result.Delivery = deliveryFor(a).PublishComment(ctx, result.Request)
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
	cfg := huma.DefaultConfig("Vernier Delivery Test", "1.0.0")
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath, cfg.CreateHooks = "", "", "", nil
	api := humachi.New(r, cfg)

	a.registerCoreRoutes(api)
	a.registerPRRoutes(api)

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		a.credentials().IssueOperatorSessionCookie(w, req, host)
		w.WriteHeader(http.StatusOK)
	})
	return r
}

func (a *App) registerCoreRoutes(api huma.API) {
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
}

func (a *App) registerPRRoutes(api huma.API) {
	svc := &integrations.PRService{
		DB: a.db, Project: a.project, Repos: a.repos,
		ActiveBranch: a.activeBranchName, BaseBranch: a.baseBranchName,
		Lock: func(context.Context, string) (func(), error) {
			prMergeMu.Lock()
			return prMergeMu.Unlock, nil
		},
	}
	remote := integrations.PullRequests{Connect: func(ctx context.Context, url, provider string) (*gitcheck.PRProviderClient, gitcheck.PRAPIRemoteInfo, error) {
		cl := *svc
		cl.Provider = a.prProvider.Load()
		return cl.Connect(ctx, url, provider)
	}}
	integrations.RegisterPRAPI(api, svc, remote, func(ctx context.Context, raw []byte) (integrations.PublishResponse, error) {
		del := *svc
		if push := a.prPush.Load(); push != nil {
			del.Push = *push
		}
		return del.Publish(ctx, raw)
	})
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
