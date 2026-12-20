package transaction_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func TestPreparedCommitPlan(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	base := f.git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo.Path, "example.txt"), []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("add", "example.txt")
	f.git("commit", "-m", "test: example")
	tip := f.git("rev-parse", "HEAD")
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Сверка"}, 200)
	cmd := Command{Action: "plan", Task: id, Rows: []Criteria{{Text: "Документы", Paths: []string{"docs/"}}, {Text: "Пример", Paths: []string{"example.txt"}}}}
	f.post(t, cmd, 200)
	request := f.Tasks[0].Request
	var ref string
	if err := f.app.db.QueryRow(t.Context(), "select artifact_ref from review_request where id=$1", request).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	get := func(part int, sha string, want int) gitcheck.PlanCheck {
		t.Helper()
		path := fmt.Sprintf("%s/api/plan-check/%d?plan=1&part=%d&base=%s&sha=%s&ref=%s", origin, request, part, base, sha, url.QueryEscape(ref))
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-VRN-Desk", "1")
		attachOperatorSession(req, f.handler, testHost)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var report gitcheck.PlanCheck
		if want == 200 && json.Unmarshal(rec.Body.Bytes(), &report) != nil {
			t.Fatal("invalid report")
		}
		return report
	}
	if r := get(1, tip, 200); r.Changed != 1 || len(r.Outside) != 1 || r.Outside[0] != "example.txt" {
		t.Fatal(r)
	}
	if r := get(2, tip, 200); len(r.Outside) != 0 || r.SHA != tip {
		t.Fatal(r)
	}
	get(1, "HEAD", 400)
	foreign := App{db: f.app.db}
	foreign.project = "other"
	foreign.repos = map[string]gitcheck.Repository{"other": {Key: "other", Path: repo.Path, Branch: repo.Branch}}
	if _, err := checkPreparedCommit(&foreign, t.Context(), &planCheckInput{ID: request, Plan: 1, Part: 1, Ref: ref, Base: base, SHA: tip}); err == nil {
		t.Fatal("foreign project")
	}
	cmd.Replace = true
	cmd.Rows[0].Text = "Новый план"
	f.post(t, cmd, 200)
	get(1, tip, 404)
}

func TestPlanDiff(t *testing.T) {
	f := newMergeFixture(t)
	// Join background readers before testing the same request under a different project.
	f.app.coordination().StopCoordinatorChief()
	f.app.coordination().StopCoordinatorIntake()
	f.app.coordination().StopCoordinator()
	get := func(id int64, want int) string {
		t.Helper()
		req := httptest.NewRequest("GET", fmt.Sprintf("%s/api/plan-diff/%d", origin, id), nil)
		if want != 403 {
			req.Header.Set("X-VRN-Desk", "1")
			attachOperatorSession(req, f.handler, testHost)
		}
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("request %d HTTP %d want %d: %s", id, rec.Code, want, rec.Body)
		}
		return rec.Body.String()
	}
	plan := func(title string) Command {
		task := f.post(t, Command{Action: "create", Repo: f.app.project, Title: title}, 200)
		number := f.Tasks[len(f.Tasks)-1].Number
		b := &openspec.Bundle{Change: "add-export", Files: []openspec.File{
			{Path: "docs/adr/ADR-0001-export.md", Body: "---\nstatus: proposed\naffects_c4: [desk]\ncapabilities: [mail]\n---\n# ADR-0001: Export\n"},
			{Path: "openspec/architecture.yaml", Body: "components:\n  - {id: desk, capabilities: [mail]}\n"},
			{Path: "openspec/changes/add-export/proposal.md", Body: fmt.Sprintf("---\ntask: VRN-%d\nadrs: [ADR-0001]\n---\n# %s\n", number, title)},
			{Path: "openspec/changes/add-export/specs/mail/spec.md", Body: "## ADDED Requirements\n\n### Requirement: Export\n\nSystem SHALL export.\n\n#### Scenario: Example\n\n- **WHEN** asked\n- **THEN** export\n"},
		}}
		cmd := Command{Action: "plan", Task: task, Rows: []Criteria{{Text: title, Paths: []string{"openspec/", "docs/adr/"}}}, OpenSpec: b}
		f.post(t, cmd, 200)
		cmd.Replace = true
		return cmd
	}
	cmd := plan("Original")
	first := f.Tasks[0].Request
	plan("Foreign")
	other := f.Tasks[1].Request
	cmd.OpenSpec.Files[2].Body = strings.Replace(cmd.OpenSpec.Files[2].Body, "Original", "Updated", 1)
	f.post(t, cmd, 200)
	second := f.Tasks[0].Request
	rev := f.Rev
	get(first, 404)
	get(other, 404)
	get(second, 403)
	var response struct {
		From, To int
		Files    []openspec.DocumentDiff
	}
	raw := get(second, 200)
	if err := json.Unmarshal([]byte(raw), &response); err != nil || response.From != 1 || response.To != 2 || len(response.Files) != 1 || !strings.Contains(response.Files[0].Patch, "-# Original\n+# Updated") || strings.Contains(raw, "Foreign") {
		t.Fatalf("diff %s %v", raw, err)
	}
	saved := f.app.project
	f.app.project = "unrelated"
	get(second, 404)
	f.app.project = saved
	f.read(t)
	if f.Rev != rev {
		t.Fatal("read changed revision")
	}
	cmd.Rows[0].Text = "Updated criterion"
	f.post(t, cmd, 200)
	if body := get(f.Tasks[0].Request, 200); !strings.Contains(body, "\"files\":[]") {
		t.Fatal(body)
	}
	plain := cmd
	plain.OpenSpec = nil
	plain.Spec = "# Plain"
	f.post(t, plain, 200)
	get(f.Tasks[0].Request, 404)
	f.post(t, cmd, 200)
	get(f.Tasks[0].Request, 404)
	if got := get(second, 200); got != raw {
		t.Fatal("earlier diff changed")
	}
	f.accept(t, "Result")
	get(f.Tasks[2].History[0].ID, 404)
}
