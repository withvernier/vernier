package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func identityProject(t *testing.T, dir, repo string) *App {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_COORDINATOR_CONFIG_DIR", t.TempDir())
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_EMBED_MODEL", "")
	t.Setenv("VRN_EMBED_URL", "")
	app, err := OpenProject(t.Context(), dir, repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.Exec(t.Context(), `UPDATE coordinator_settings SET mode = 'paused' WHERE id = 1`); err != nil {
		app.Close()
		t.Fatal(err)
	}
	return app
}

func identitySnapshot(t *testing.T, app *App) StateSnapshot {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/state", nil)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
	rec := httptest.NewRecorder()
	app.Handler(testHost).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
	}
	var state StateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if app.project == "" {
		if state.ProjectID != "" || state.RepositoryID != "" {
			t.Fatal("demo leaked project identity")
		}
		return state
	}
	if state.Project != app.project || state.Repos[app.project].Key != app.project ||
		len(state.ProjectID) != 36 || len(state.RepositoryID) != 36 || state.ProjectID == state.RepositoryID {
		t.Fatal("missing or incompatible project identity")
	}
	return state
}

func TestProjectIdentityUpgrade(t *testing.T) {
	dir, repo := newTempDeskDir(t, "ctx-id-"), initTestGitRepo(t)
	var old StateSnapshot
	func() {
		app := identityProject(t, dir, repo)
		defer app.Close()
		c := client{handler: app.Handler(testHost)}
		c.read(t)
		c.post(t, Command{Action: "receive", Title: "Existing letter", Body: "Before upgrade"}, 200)
		old = identitySnapshot(t, app)
		if !strings.Contains(string(old.Data), "Before upgrade") {
			t.Fatal("fixture letter missing")
		}
		if _, err := app.db.Exec(t.Context(), "ALTER TABLE desk_project DROP COLUMN project_id, DROP COLUMN repository_id"); err != nil {
			t.Fatal(err)
		}
	}()
	if other, err := OpenProject(t.Context(), dir, initTestGitRepo(t), "main"); err == nil {
		other.Close()
		t.Fatal("wrong checkout accepted")
	}
	read := func() StateSnapshot {
		app := identityProject(t, dir, repo)
		defer app.Close()
		return identitySnapshot(t, app)
	}
	first, second := read(), read()
	if first.ProjectID == old.ProjectID || first.RepositoryID == old.RepositoryID ||
		first.ProjectID != second.ProjectID || first.RepositoryID != second.RepositoryID ||
		old.Project != first.Project || first.Project != second.Project ||
		string(first.Data) != string(old.Data) || string(second.Data) != string(old.Data) {
		t.Fatal("upgrade lost state or regenerated permanent IDs")
	}
	demo, err := Open(t.Context(), newTempDeskDir(t, "ctx-id-demo-"), "", "main")
	if err != nil {
		t.Fatal(err)
	}
	defer demo.Close()
	identitySnapshot(t, demo)
}

func TestProjectIdentityRestore(t *testing.T) {
	repo := initTestGitRepo(t)
	src, dst := newTempDeskDir(t, "ctx-id-src-"), newTempDeskDir(t, "ctx-id-dst-")
	var before StateSnapshot
	var backup string
	func() {
		app := identityProject(t, src, repo)
		defer app.Close()
		before = identitySnapshot(t, app)
		result, err := BackupCreate(t.Context(), BackupCreateOptions{DataDir: src, OutDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		backup = result.Dir
	}()
	func() {
		app := identityProject(t, dst, repo)
		defer app.Close()
		independent := identitySnapshot(t, app)
		if independent.Project != before.Project || independent.ProjectID == before.ProjectID ||
			independent.RepositoryID == before.RepositoryID {
			t.Fatal("independent installation derived IDs from checkout")
		}
	}()
	result, err := BackupRestore(t.Context(), BackupRestoreOptions{BackupDir: backup, DataDir: dst})
	if err != nil || !result.Restored || !result.Verified {
		t.Fatalf("restore failed: %v", err)
	}
	restored := identityProject(t, dst, repo)
	defer restored.Close()
	got := identitySnapshot(t, restored)
	if got.Project != before.Project || got.ProjectID != before.ProjectID || got.RepositoryID != before.RepositoryID {
		t.Fatal("restored IDs differ from original")
	}
}
