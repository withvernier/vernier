package desktest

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
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/eval"
	"vernier/internal/openspec"
)

// RequirePG skips PostgreSQL tests when -short or VRN_SKIP_PG_TESTS is enabled.
func RequirePG(t testing.TB) {
	t.Helper()
	skip := strings.TrimSpace(os.Getenv("VRN_SKIP_PG_TESTS"))
	if testing.Short() || skip == "1" || strings.EqualFold(skip, "true") {
		t.Skip("PostgreSQL integration test disabled")
	}
}

// ChdirDesk switches the test process working directory to internal/desk so
// migrated tests using relative repository paths resolve identically.
func ChdirDesk() {
	if packageDirErr != nil {
		return
	}
	root := packageDir
	for {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			_ = os.Chdir(filepath.Join(root, "internal", "desk"))
			return
		}
		parent := filepath.Dir(root)
		if parent == root {
			return
		}
		root = parent
	}
}

const (
	TestHost           = "127.0.0.1:8765"
	Origin             = "http://" + TestHost
	OperatorCookieName = "ctx_operator_session"
)

// ModuleRoot walks up from packageDir to locate the repository go.mod directory.
func ModuleRoot(t testing.TB) string {
	t.Helper()
	if packageDirErr != nil {
		t.Fatal(packageDirErr)
	}
	root := packageDir
	for {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			return root
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatalf("cannot locate go.mod from %s", packageDir)
		}
		root = parent
	}
}

// ReadDeskSQL loads a SQL asset from internal/desk/<name> regardless of test package depth.
func ReadDeskSQL(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(ModuleRoot(t), "internal", "desk", name))
	if err != nil {
		t.Fatalf("read internal/desk/%s: %v", name, err)
	}
	return string(data)
}

func TempDeskDir(t testing.TB, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func RunGit(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func InitGitRepo(t testing.TB) string {
	t.Helper()
	repo := t.TempDir()
	RunGit(t, repo, "init", "--template=", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	RunGit(t, repo, "add", "README.md")
	RunGit(t, repo, "commit", "-m", "init")
	return repo
}

func WriteAndCommit(t testing.TB, dir, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	RunGit(t, dir, "add", rel)
	RunGit(t, dir, "commit", "-m", msg)
	return RunGit(t, dir, "rev-parse", "HEAD")
}

func AddWorktree(t testing.TB, repoPath, branch string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), strings.ReplaceAll(branch, "/", "-"))
	RunGit(t, repoPath, "worktree", "add", "-b", branch, dir)
	return dir
}

func IsolateMergeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_MERGE_CHECKS", "")
	if err := os.Unsetenv("VRN_MERGE_CHECKS"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".vernier", "merge-checks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func MustExec(t testing.TB, ctx context.Context, db *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func AssertRowInt(t testing.TB, ctx context.Context, db *pgxpool.Pool, query string, want int) int {
	t.Helper()
	var got int
	if err := db.QueryRow(ctx, query).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want >= 0 && got != want {
		t.Fatalf("query %q: got %d, want %d", query, got, want)
	}
	if want < 0 && got == 0 {
		t.Fatalf("query %q: expected non-zero count", query)
	}
	return got
}

func ValidEvalScenarioReport(sha, tree string) string {
	r := eval.Report{
		Ref: "HEAD", CommitSHA: sha, TreeSHA: tree, Passed: true,
		Checks: []eval.CheckResult{{Command: "go test -race ./...", ExitCode: 0, Passed: true, Output: "ok\tvernier/internal/desk\t0.01s\n"}},
	}
	r.EvidenceSHA256 = eval.ComputeEvidenceSHA256(r)
	return eval.FormatEvalScenarioReport(r)
}

func OperatorCookie(h http.Handler, host string) *http.Cookie {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == OperatorCookieName {
			return ck
		}
	}
	return nil
}

func AttachOperatorSession(req *http.Request, h http.Handler, host string) {
	if ck := OperatorCookie(h, host); ck != nil {
		req.AddCookie(ck)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
}

type Snapshot struct {
	Rev     int64
	Tasks   []Card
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

type Card struct {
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

func (s Snapshot) Task(t *testing.T, number int64) Card {
	t.Helper()
	for _, c := range s.Tasks {
		if c.Number == number {
			return c
		}
	}
	t.Fatalf("missing VRN-%d", number)
	return Card{}
}

type Client struct {
	Handler http.Handler
	Cookie  *http.Cookie
	Snapshot
}

func (c *Client) EnsureSession(t *testing.T) {
	t.Helper()
	ck := OperatorCookie(c.Handler, TestHost)
	if ck == nil {
		t.Fatalf("GET / did not issue %s cookie", OperatorCookieName)
	}
	c.Cookie = ck
}

func (c *Client) Read(t *testing.T) {
	t.Helper()
	c.EnsureSession(t)
	req := httptest.NewRequest("GET", Origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(c.Cookie)
	rec := httptest.NewRecorder()
	c.Handler.ServeHTTP(rec, req)
	var view struct {
		Data  Snapshot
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
	c.Snapshot = view.Data
}

func (c *Client) PostRaw(t *testing.T, action string, raw []byte, want int) string {
	t.Helper()
	c.EnsureSession(t)
	before := c.Snapshot
	req := httptest.NewRequest("POST", Origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", Origin)
	req.AddCookie(c.Cookie)
	rec := httptest.NewRecorder()
	c.Handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d, want %d: %s", action, rec.Code, want, rec.Body)
	}
	c.Read(t)
	if want != 200 {
		if diff := cmp.Diff(before, c.Snapshot); diff != "" {
			t.Fatalf("desk state (-want +got):\n%s", diff)
		}
		return ""
	}
	if c.Rev != before.Rev+1 {
		t.Fatalf("%s revision %d after %d", action, c.Rev, before.Rev)
	}
	var result struct{ Task string }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Task
}
