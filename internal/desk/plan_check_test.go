package desk

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/gitcheck"
)

func TestPreparedCommitPlan(t *testing.T) {
	f := newMergeFixture(t)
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
	if _, err := foreign.checkPreparedCommit(t.Context(), &planCheckInput{ID: request, Plan: 1, Part: 1, Ref: ref, Base: base, SHA: tip}); err == nil {
		t.Fatal("foreign project")
	}
	cmd.Replace = true
	cmd.Rows[0].Text = "Новый план"
	f.post(t, cmd, 200)
	get(1, tip, 404)
}
