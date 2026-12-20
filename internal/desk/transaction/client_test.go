package transaction_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
	"vernier/internal/openspec"
)

var (
	openPoolMu sync.Mutex
	openPools  []*pgxpool.Pool
)

type snapshot struct {
	Rev     int64
	Tasks   []card
	Sources []struct {
		ID                      int64
		Title, Revision, Digest string
	}
	Letters []struct {
		ID                             int64
		Parent                         *int64
		Task, Status, Thread, External string
		Private                        bool
	}
}

type card struct {
	ID, State, Parent     string
	Number, Request, Plan int64
	Parts                 []struct {
		Text, Previous, State, Reason            string
		Paths, PreviousPaths                     []string
		Source, PreviousSource, Version, Request int64
	}
	History []struct {
		ID                      int64
		Decision, Reason, Proof string
		Spec, Ref               string
		OpenSpec                *openspec.Bundle
	}
}

func (s snapshot) task(t *testing.T, number int64) card {
	t.Helper()
	for _, c := range s.Tasks {
		if c.Number == number {
			return c
		}
	}
	t.Fatalf("missing VRN-%d", number)
	return card{}
}

type client struct {
	handler http.Handler
	cookie  *http.Cookie
	snapshot
}

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == operatorSessionCookie {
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

func (c *client) ensureSession(t *testing.T) {
	t.Helper()
	ck := operatorCookieForHandler(c.handler, testHost)
	if ck == nil {
		t.Fatalf("GET / did not issue %s cookie", operatorSessionCookie)
	}
	c.cookie = ck
}

func (c *client) read(t *testing.T) {
	t.Helper()
	c.ensureSession(t)
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	var view struct {
		Data  snapshot
		Scope string
	}
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("state HTTP %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Scope != "" {
		t.Fatal("OpenViking unexpectedly enabled")
	}
	c.snapshot = view.Data
}

func (c *client) post(t *testing.T, cmd Command, want int) string {
	t.Helper()
	c.ensureSession(t)
	before := c.snapshot
	if cmd.Rev == 0 {
		cmd.Rev = before.Rev
	}
	body, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(body))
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
		if diff := cmp.Diff(before, c.snapshot); diff != "" {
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

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

type mergeFixture struct {
	*projectFixture
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	return &mergeFixture{newProjectFixture(t)}
}

func (f *mergeFixture) accept(t *testing.T, title string) string {
	t.Helper()
	repo := f.app.repos[f.app.project]
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title}}}, 200)
	current := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: current().Request}, 200)
	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: f.git("rev-parse", "HEAD")}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	if run == 0 {
		t.Fatal("missing run")
	}
	f.git("commit", "--allow-empty", "-m", "test: "+title)
	sha := f.git("rev-parse", "HEAD")
	f.post(t, Command{Action: "submit", Task: id, Part: start.Part, Root: start.Root, Branch: start.Branch, Run: run, SHA: sha, Body: "tested"}, 200)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, 200)
	if current().State != "merge_due" {
		t.Fatalf("not waiting for merge: %+v", current())
	}
	return sha
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := runReadOnlyGit(t.Context(), dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return out
}

func runReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func featureProject(t *testing.T, server string) *App {
	t.Helper()
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	root := desktest.TempDeskDir(t, "ctx-features-")
	t.Setenv("HOME", root)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_JIRA_URL", server)
	t.Setenv("VRN_JIRA_TOKEN", "")
	if server != "" {
		t.Setenv("VRN_JIRA_TOKEN", "test-only")
	}
	repoDir := filepath.Join(root, "empty")
	initRepo := exec.Command("git", "init", "-b", "main", "--template=", repoDir)
	initRepo.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := initRepo.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	jiraClient, err := jira.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	_, pool := pgSuite.Database(t, desktest.Project)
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
	a := &App{
		db:       pool,
		project:  repo.Key,
		repos:    map[string]gitcheck.Repository{repo.Key: repo},
		jira:     jiraClient,
		authRoot: filepath.Join(root, "desk"),
	}
	if err := os.MkdirAll(a.authRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	a.credentials()
	return a
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	root := a.repos[a.project].Path
	runTestGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	runTestGit(t, root, "switch", "-c", "feat/one")
	f := &projectFixture{
		client: client{handler: a.Handler(testHost)},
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
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	_, pool := pgSuite.Database(t, desktest.Demo)
	openPoolMu.Lock()
	openPools = append(openPools, pool)
	openPoolMu.Unlock()
}

func Open(ctx context.Context, root, _, _ string) (*App, error) {
	openPoolMu.Lock()
	if len(openPools) == 0 {
		openPoolMu.Unlock()
		return nil, errors.New("no test database queued by requireDeskPostgres")
	}
	pool := openPools[len(openPools)-1]
	openPools = openPools[:len(openPools)-1]
	openPoolMu.Unlock()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	demo, err := gitcheck.Demo(ctx, filepath.Join(root, "example-git"))
	if err != nil {
		return nil, err
	}
	a := &App{
		db:       pool,
		repos:    map[string]gitcheck.Repository{demo.Key: demo},
		authRoot: root,
	}
	a.credentials()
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

var poolTBs sync.Map

func initTempPGPool(t *testing.T, _ string) (*pgxpool.Pool, string) {
	t.Helper()
	name, pool := pgSuite.Database(t, desktest.Project)
	poolTBs.Store(pool, t)
	t.Cleanup(func() { poolTBs.Delete(pool) })
	return pool, name
}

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

func assertNoSchemaDDLReapplied(t *testing.T, executed []string) {
	t.Helper()
	allowed := map[string]bool{"000_create_schema.sql": true, "011_trgm_extension.sql": true, "012_search_trgm_index.sql": true}
	for _, name := range executed {
		if !allowed[name] {
			t.Fatalf("unexpected schema migration %s re-applied on already-migrated DB: %v", name, executed)
		}
	}
}
