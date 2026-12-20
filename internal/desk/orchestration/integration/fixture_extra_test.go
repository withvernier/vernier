package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/completion"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/routes"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

const (
	commandStatusReserved     = commands.CommandStatusReserved
	commandStatusSucceeded    = commands.CommandStatusSucceeded
	commandStatusFailed       = commands.CommandStatusFailed
	commandStatusUncertain    = commands.CommandStatusUncertain
	operatorSessionCookieName = auth.OperatorSessionCookieName
	maxAPIBodyBytes           = deskkit.MaxAPIBodyBytes
)

type (
	hookBindingResponse = runtime.HookBindingResponse
	PartDecision        = transaction.PartDecision
)

func credentials(a *App) *auth.Credentials {
	a.auth.EnsureAuth(a.authRoot)
	return &a.auth
}

func (a *App) readState(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	err := a.db.QueryRow(ctx, a.stateQuery).Scan(&raw)
	return raw, err
}

func (a *App) readKnowledge(ctx context.Context) (knowledge.KnowledgeResponse, error) {
	repo, ok := a.activeRepo()
	if !ok {
		return knowledge.KnowledgeResponse{}, errors.New("knowledge unavailable")
	}
	return a.catalog.Read(ctx, repo, transaction.CheckNoSecrets)
}

func (a *App) claims() *knowledge.Claims {
	c := &knowledge.Claims{
		Queries:      dbgen.New(a.db),
		CheckSecrets: transaction.CheckNoSecrets,
		ValidID:      deskkit.IsUUID,
	}
	if repo, ok := a.repos[a.project]; a.project != "" && ok {
		c.Repo = &repo
	}
	return c
}

func (a *App) listClaims(ctx context.Context, p deskkit.Principal) (knowledge.ClaimsListResponse, error) {
	return a.claims().ListClaims(ctx, p, 0, "", nil, nil)
}

type searchBridge struct{ app *App }

func (a *App) search() searchBridge { return searchBridge{app: a} }

func (s searchBridge) ReadKnowledge(ctx context.Context) (knowledge.KnowledgeResponse, error) {
	return s.app.readKnowledge(ctx)
}

func (f *projectFixture) candidateStart(t *testing.T, title string, paths ...string) Command {
	t.Helper()
	id := f.post(t, Command{Action: "create", Repo: f.app.project, Title: title}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title, Paths: paths}}}, 200)
	f.post(t, Command{Action: "approve", ID: f.Tasks[len(f.Tasks)-1].Request}, 200)
	return Command{
		Task: id, Action: "start",
		Root:   f.app.repos[f.app.project].Path,
		Branch: f.git("branch", "--show-current"),
		SHA:    f.git("rev-parse", "HEAD"),
		Part:   "R1",
	}
}

func (f *projectFixture) blockedCandidate(t *testing.T, c Command, want ...string) {
	t.Helper()
	c.Rev = f.Rev
	rec := postFeature(f.handler, c)
	if rec.Code != 400 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
	}
	for _, s := range want {
		if !strings.Contains(rec.Body.String(), s) {
			t.Fatalf("missing %q: %s", s, rec.Body)
		}
	}
	rev := f.Rev
	f.read(t)
	if f.Rev != rev {
		t.Fatal("rejected action changed revision")
	}
}

type questionView struct {
	ID         int64
	Options    []string
	Answer     string
	AnsweredAt string `json:"answered_at"`
	Obsolete   bool
}

type publicationView struct{ Issue, Body, Server, Status, Comment string }

type featureState struct {
	Rev     int64
	Letters []questionView
	Tasks   []struct {
		History []struct {
			ID          int64
			Decision    string
			Publication *publicationView
		}
	}
}

func readFeatures(t *testing.T, h http.Handler) featureState {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var view struct{ Data featureState }
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != 200 || view.Data.Rev < 1 {
		t.Fatalf("state failed: HTTP %d: %v", rec.Code, err)
	}
	return view.Data
}

type stateDiffComment struct {
	ID         int64  `json:"id"`
	FilePath   string `json:"file_path"`
	LineNumber int    `json:"line_number"`
	LineKey    string `json:"line_key"`
	CommitSHA  string `json:"commit_sha"`
	Body       string `json:"body"`
	Author     string `json:"author"`
	CreatedAt  string `json:"created_at"`
}

type stateWithDiffComments struct {
	Tasks []struct {
		ID    string `json:"id"`
		Parts []struct {
			Key          string             `json:"key"`
			State        string             `json:"state"`
			Reason       string             `json:"reason"`
			DiffComments []stateDiffComment `json:"diff_comments"`
		} `json:"parts"`
		History []struct {
			ID           int64              `json:"id"`
			Key          string             `json:"key"`
			Decision     string             `json:"decision"`
			Reason       string             `json:"reason"`
			DiffComments []stateDiffComment `json:"diff_comments"`
		} `json:"history"`
	} `json:"tasks"`
}

func readStateDiffComments(t *testing.T, app *App, handler http.Handler) stateWithDiffComments {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://"+testHost+"/api/state", nil)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state failed: %d %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data stateWithDiffComments `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode /api/state: %v", err)
	}
	return env.Data
}

var (
	openPoolMu      sync.Mutex
	openTB          testing.TB
	openPoolsByRoot = map[string]*pgxpool.Pool{}
	openStateQuery  string
	tempPoolTB      sync.Map
)

func requireDeskPostgres(t testing.TB) {
	t.Helper()
	desktest.RequirePG(t)
	q := desktest.ReadDeskSQL(t, "state.sql")
	openPoolMu.Lock()
	openStateQuery = q
	openTB = t
	openPoolMu.Unlock()
	t.Cleanup(func() {
		openPoolMu.Lock()
		if openTB == t {
			openTB = nil
		}
		openPoolMu.Unlock()
	})
}

func acquireOpenPool(root, templateName string) (*pgxpool.Pool, testing.TB, string, bool, error) {
	openPoolMu.Lock()
	defer openPoolMu.Unlock()
	tb := openTB
	sq := openStateQuery
	if pool, ok := openPoolsByRoot[root]; ok {
		return pool, tb, sq, true, nil
	}
	if tb == nil {
		return nil, nil, "", false, errors.New("no test database queued by requireDeskPostgres")
	}
	_, pool := pgSuite.Database(tb, templateName)
	openPoolsByRoot[root] = pool
	tb.Cleanup(func() {
		openPoolMu.Lock()
		if openPoolsByRoot[root] == pool {
			delete(openPoolsByRoot, root)
		}
		openPoolMu.Unlock()
	})
	return pool, tb, sq, false, nil
}

func Open(ctx context.Context, root, _, _ string) (*App, error) {
	pool, _, sq, _, err := acquireOpenPool(root, desktest.Demo)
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
	a := &App{
		db:         pool,
		repos:      map[string]gitcheck.Repository{demo.Key: demo},
		authRoot:   root,
		stateQuery: sq,
		facts:      completion.NewStore(),
	}
	a.auth.EnsureAuth(a.authRoot)
	if err := a.mergeService().ReconcileMerges(ctx); err != nil {
		return nil, err
	}
	if _, err := crashdb.New(a.db).CrashReconcileAllReservedCommands(ctx, crashdb.CrashReconcileAllReservedCommandsParams{
		NextStatus:     commandStatusUncertain,
		ErrorText:      "Сервер перезапущен до завершения команды. Проверьте состояние перед повтором.",
		ExpectedStatus: commandStatusReserved,
	}); err != nil {
		return nil, err
	}
	return a, nil
}

func operationResponseTimeout(a *App, path string) time.Duration {
	const longRunningWriteTimeout = 6 * time.Minute
	switch routes.StripProjectAPIPrefix(path) {
	case "/api/git/merge", "/api/git/merge-batch":
		return max(longRunningWriteTimeout, a.mergeService().MergeOperationBudget()+15*time.Second)
	default:
		return longRunningWriteTimeout
	}
}

func initTempPGPool(t *testing.T, _ string) (*pgxpool.Pool, string) {
	t.Helper()
	name, pool := pgSuite.Database(t, desktest.Project)
	tempPoolTB.Store(pool, t)
	t.Cleanup(func() { tempPoolTB.Delete(pool) })
	return pool, name
}

type migrationRunner struct{ app *App }

func migrationsFor(a *App) migrationRunner { return migrationRunner{app: a} }

func (m migrationRunner) migrateWithTrace(ctx context.Context) ([]*goose.MigrationResult, []string, error) {
	tb, ok := tempPoolTB.Load(m.app.db)
	if !ok {
		return nil, nil, errors.New("test pool not registered by initTempPGPool")
	}
	return desktest.MigrateWithTrace(tb.(testing.TB), ctx, m.app.db)
}

func mustExec(t testing.TB, ctx context.Context, db *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	desktest.MustExec(t, ctx, db, query, args...)
}
