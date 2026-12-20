package intake_test

import (
	"bytes"
	"context"
	"encoding/json"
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

	"vernier/internal/desk/auth"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/events"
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
	StreamEvent             = events.StreamEvent
	UniversalSearchHit      = knowledge.UniversalSearchHit
	UniversalSearchResponse = knowledge.UniversalSearchResponse
	telemetryListResponse   = knowledge.TelemetryListResponse
	syncSnapshotResponse    = knowledge.SyncSnapshotResponse
	card                    = desktest.Card
)

type snapshot struct {
	desktest.Snapshot
}

func (s snapshot) task(t *testing.T, number int64) card {
	t.Helper()
	return s.Snapshot.Task(t, number)
}

const (
	testHost                  = desktest.TestHost
	origin                    = desktest.Origin
	operatorSessionCookieName = auth.OperatorSessionCookieName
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
	stateQuery     string
	activeTestMu   sync.Mutex
	activeTestTB   testing.TB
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
	desktest.RequirePG(t)
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	activeTestMu.Lock()
	activeTestTB = t
	activeTestMu.Unlock()
	t.Cleanup(func() {
		activeTestMu.Lock()
		if activeTestTB == t {
			activeTestTB = nil
		}
		activeTestMu.Unlock()
	})
}

func currentTestTB() testing.TB {
	activeTestMu.Lock()
	defer activeTestMu.Unlock()
	return activeTestTB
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
	db          *pgxpool.Pool
	authRoot    string
	project     string
	repos       map[string]gitcheck.Repository
	branchState branchMirror
	auth        auth.Credentials
	stream      events.Hub
	cache       knowledge.Cache
	indexMu     sync.Mutex
	embedMu     sync.RWMutex
	embedder    *rag.HTTPEmbedder
}

func (a *App) Close() {}

func (a *App) OperatorToken() string  { return a.credentials().OperatorToken() }
func (a *App) ConnectorToken() string { return a.credentials().ConnectorToken() }

func (a *App) ShutdownEvents(ctx context.Context) error {
	return a.stream.Shutdown(ctx)
}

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
	t := currentTestTB()
	_, pool := pgSuite.Database(t, desktest.Demo)
	return &App{db: pool, authRoot: root, repos: map[string]gitcheck.Repository{}}, nil
}

func OpenProject(ctx context.Context, root, repoDir, branch string) (*App, error) {
	t := currentTestTB()
	_, pool := pgSuite.Database(t, desktest.Project)
	repo, err := gitcheck.Open(ctx, repoDir, branch)
	if err != nil {
		return nil, err
	}
	_, _ = pool.Exec(ctx, `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, $2) ON CONFLICT (id) DO UPDATE SET repo=$1, branch=$2`, repo.Key, branch)
	return &App{
		db:       pool,
		authRoot: root,
		project:  repo.Key,
		repos:    map[string]gitcheck.Repository{repo.Key: repo},
	}, nil
}

func featureProject(t *testing.T, _ string) *App {
	t.Helper()
	if stateQuery == "" {
		stateQuery = desktest.ReadDeskSQL(t, "state.sql")
	}
	_, pool := pgSuite.Database(t, desktest.Project)
	root := desktest.TempDeskDir(t, "ctx-intake-")
	repoDir := filepath.Join(root, "empty")
	cmd := exec.Command("git", "init", "-b", "main", "--template=", repoDir)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1"}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pool.Exec(t.Context(), `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, 'main') ON CONFLICT (id) DO UPDATE SET repo=$1, branch='main'`, repo.Key)
	return &App{
		db:       pool,
		authRoot: filepath.Join(root, "desk"),
		project:  repo.Key,
		repos:    map[string]gitcheck.Repository{repo.Key: repo},
	}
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
	handler http.Handler
	cookie  *http.Cookie
	snapshot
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
		Data  snapshot
		Scope string
	}
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("state HTTP %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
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
	_, _ = pool.Exec(t.Context(), `INSERT INTO ctx_next.desk_project(id, repo, branch) VALUES (1, $1, 'main') ON CONFLICT (id) DO UPDATE SET repo=$1, branch='main'`, repo.Key)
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
	return &mergeFixture{f}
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
