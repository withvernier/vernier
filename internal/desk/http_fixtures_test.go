package desk

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
