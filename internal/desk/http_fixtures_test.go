package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"

	"github.com/google/go-cmp/cmp"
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

func assertDeskReplyMigrationAndLateThreadBinding(t *testing.T, c *client, a *App, start func() *App) *App {
	t.Helper()
	t.Run("reply migration and branching", func(t *testing.T) {
		c.post(t, Command{Action: "receive", Title: "VRN-102", Body: "Root", Private: true}, 200)
		initial := c.Letters[0]
		if initial.Parent != nil || initial.Thread == "" || initial.External == "" {
			t.Fatalf("invalid root letter: %+v", initial)
		}
		// Restore the original v1 layout in this isolated test cluster.
		if _, err := a.db.Exec(t.Context(), "drop table reply"); err != nil {
			t.Fatal(err)
		}
		before := c.snapshot
		a.Close()
		a = nil
		a = start()
		c.handler = a.Handler(testHost)
		c.read(t)
		if diff := cmp.Diff(before, c.snapshot); diff != "" {
			t.Fatalf("desk state (-want +got):\n%s", diff)
		}
		cmd := Command{Action: "receive", Title: "Re: report", Body: "See VRN-103", Sender: "Вы"}
		cmd.ID = initial.ID + 1000
		c.post(t, cmd, 400)
		cmd.ID, cmd.Task = initial.ID, c.task(t, 103).ID
		c.post(t, cmd, 400)
		cmd.Task = ""
		external := map[string]bool{initial.External: true}
		reply := func(parent int64) int64 {
			t.Helper()
			cmd.ID = parent
			if got := c.post(t, cmd, 200); got != initial.Task {
				t.Fatalf("response returned task %q, want %q", got, initial.Task)
			}
			letter := c.Letters[0]
			if letter.Parent == nil || *letter.Parent != parent || letter.Thread != initial.Thread ||
				!letter.Private || letter.Task != initial.Task || letter.Status != "linked" ||
				letter.External == "" || external[letter.External] {
				t.Fatalf("incorrect reply to %d: %+v", parent, letter)
			}
			external[letter.External] = true
			return letter.ID
		}
		first := reply(initial.ID)
		reply(first)
		cmd.Task = initial.Task
		reply(initial.ID)
		c.post(t, Command{Action: "receive", Title: "Unlinked", Body: "No task"}, 200)
		free := c.Letters[0]
		cmd.ID = free.ID
		c.post(t, cmd, 400)
		cmd.Task, cmd.Private = "", true
		c.post(t, cmd, 200)
		if got := c.Letters[0]; got.Task != "" || got.Thread != free.Thread || !got.Private || c.Letters[1].Private {
			t.Fatalf("unlinked letter or visibility changed: %+v", got)
		}
	})
	t.Run("late thread binding", func(t *testing.T) {
		c.post(t, Command{Action: "receive", Title: "A", Body: "Before task"}, 200)
		root := c.Letters[0].ID
		c.post(t, Command{Action: "receive", ID: root, Title: "A", Body: "First reply", Private: true}, 200)
		child := c.Letters[0].ID
		task := c.post(t, Command{Action: "take", ID: root}, 200)
		if c.Letters[0].Task != task || !c.Letters[0].Private || c.Letters[1].Task != task {
			t.Fatal("linking omitted an earlier reply or changed privacy")
		}
		cmd := Command{Action: "receive", ID: child, Title: "A", Body: "Another reply"}
		if id := c.post(t, cmd, 200); id != task || !c.Letters[0].Private {
			t.Fatal("reply lost task or visibility")
		}
	})
	return a
}

type projectFixture struct {
	client
	app *App
	git func(...string) string
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	t.Setenv("VRN_OV_HUB_REPO", "")
	a := featureProject(t, "")
	t.Cleanup(func() {
		a.coordination().StopCoordinatorChief()
		a.coordination().StopCoordinatorIntake()
		a.coordination().StopCoordinator()
	})
	root := a.repos[a.project].Path
	runTestGit(t, root, "commit", "--allow-empty", "-m", "test: baseline")
	runTestGit(t, root, "switch", "-c", "feat/one")
	return projectFixtureForApp(t, a)
}

func projectFixtureForApp(t *testing.T, a *App) *projectFixture {
	t.Helper()
	root := a.repos[a.project].Path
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

func operatorCookieForHandler(h http.Handler, host string) *http.Cookie {
	return desktest.OperatorCookie(h, host)
}

func attachOperatorSession(req *http.Request, h http.Handler, host string) {
	desktest.AttachOperatorSession(req, h, host)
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

type mergeFixture struct{ *projectFixture }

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

func (f *mergeFixture) confirmation(sha string) map[string]any {
	return map[string]any{"rev": f.Rev, "repo": f.app.project, "source": "feat/one", "target": "main",
		"sha": sha, "targetHead": f.git("rev-parse", "main"), "confirm_l4": true}
}

func mergeMailRequest(t *testing.T, input map[string]any) *http.Request {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/git/merge", bytes.NewReader(body))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	return req
}

func (f *mergeFixture) merge(t *testing.T, input map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := mergeMailRequest(t, input)
	attachOperatorSession(req, f.handler, testHost)
	f.handler.ServeHTTP(rec, req)
	f.read(t)
	return rec
}

func mergeBatchHTTPRequest(t *testing.T, input map[string]any) *http.Request {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/git/merge-batch", bytes.NewReader(body))
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	return req
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return desktest.RunGit(t, dir, args...)
}

func runGitAt(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return desktest.RunGit(t, dir, args...)
}

func writeAndCommit(t *testing.T, repoDir string, files map[string]string, message string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(repoDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	desktest.RunGit(t, repoDir, "add", ".")
	desktest.RunGit(t, repoDir, "commit", "-m", message)
}

func (f *projectFixture) postCheckOutcome(t *testing.T, in transaction.CheckOutcomeRequest, want int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", origin+"/api/check-outcome", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("POST /api/check-outcome HTTP %d want %d: %s", rec.Code, want, rec.Body)
	}
	if want != 200 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode reply: %v (%s)", err, rec.Body)
	}
	f.read(t)
	return out
}

func (f *mergeFixture) applyMerge(t *testing.T, input map[string]any, verified bool) {
	t.Helper()
	rec := f.merge(t, input)
	var result struct {
		Merged   bool
		Verified *bool
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || !result.Merged || result.Verified == nil || *result.Verified != verified {
		t.Fatalf("expected merged with verified=%v, HTTP %d: %s", verified, rec.Code, rec.Body)
	}
	if f.git("rev-parse", "main") != input["sha"] || f.git("rev-parse", "feat/one") != input["sha"] {
		t.Fatal("wrong branch tips after merge")
	}
}

func (f *mergeFixture) acceptOnWorktree(t *testing.T, title, branch, file, content, baseRef string) (string, string, string) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	wtPath := filepath.Join(filepath.Dir(repo.Path), "wt-"+strings.ReplaceAll(branch, "/", "-"))
	f.git("worktree", "add", "-b", branch, wtPath, baseRef)
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		wtPath = resolved
	}
	baseSHA := runGitAt(t, wtPath, "rev-parse", "HEAD")
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
	f.post(t, Command{Action: "plan", Task: id, Rows: []Criteria{{Text: title, Paths: []string{file}}}}, 200)
	current := func() card { return f.Tasks[len(f.Tasks)-1] }
	f.post(t, Command{Action: "approve", ID: current().Request}, 200)
	start := Command{Rev: f.Rev, Action: "start", Task: id, Part: "R1", Root: wtPath, Branch: branch, SHA: baseSHA}
	run := acceptedAction(t, postFeature(f.handler, start)).Run
	f.read(t)
	full := filepath.Join(wtPath, file)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitAt(t, wtPath, "add", file)
	runGitAt(t, wtPath, "commit", "-m", "feat: "+title)
	sha := runGitAt(t, wtPath, "rev-parse", "HEAD")
	f.post(t, Command{
		Action: "submit", Task: id, Part: "R1", Root: wtPath, Branch: branch, Run: run, SHA: sha, Body: "verified " + title,
	}, 200)
	f.post(t, Command{Action: "approve", ID: current().Parts[0].Request}, 200)
	if current().State != "merge_due" {
		t.Fatalf("expected %s to be merge_due, got %s", title, current().State)
	}
	return id, sha, wtPath
}

func cleanupMergedWorktree(ctx context.Context, repo, source, target string) (string, string, string) {
	sha, _ := (gitcheck.Repository{Path: repo}).Head(ctx, source)
	pin := merge.CaptureCleanupPins(ctx, repo).ForSource(source, sha, "")
	return merge.CleanupMergedWorktreesWithProtected(ctx, repo, source, target, nil, nil, pin)
}

func longRunningWriteDeadlineMiddleware(next http.Handler) http.Handler {
	return writeDeadlineMiddleware(&App{}, next)
}

func boolPtr(v bool) *bool { return &v }
