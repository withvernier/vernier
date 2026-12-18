package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/openspec"
)

func TestReviewPlanCheckCLI(t *testing.T) {
	dir, sha, _ := initCLITestGitRepo(t)
	old := review{ID: 11, Plan: 1, Ref: "review-v1", Body: `[{"Paths":["docs/"]}]`, OpenSpec: &openspec.Bundle{Change: "example", Files: []openspec.File{{Path: "sample.txt", Body: "old content"}}}}
	current := review{ID: 12, Plan: 2, Ref: "review-v2", Body: `[{"Paths":["sample.txt"]},{"Paths":["src/"]}]`, OpenSpec: &openspec.Bundle{Change: "example", Files: []openspec.File{{Path: "sample.txt", Body: "baseline\n"}}}}
	s := state{Project: "example", Repos: map[string]struct{ Path, Branch string }{"example": {dir, "main"}}}
	s.Data.Rev = 2
	s.Data.Tasks = []task{{Number: 100, Request: 12, Plan: 2, Repo: s.Project, Branch: "main", History: []review{old, current, {ID: 13, Key: "R1", Plan: 2}}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/state" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if err := json.NewEncoder(w).Encode(s); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	runReview := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		params := append([]string{"-port", strings.TrimPrefix(server.URL, "http://127.0.0.1:"), "review"}, args...)
		if err := RunAgent(t.Context(), "vrn-agent", params, strings.NewReader(""), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	raw := runReview("12", "-part", "R1", "-base", sha, "-sha", sha)
	for _, field := range []string{`"project":"example"`, `"ref":"review-v2"`, `"current":true`, `"plan":2`, `"request":12`, `"mismatches":[]`, `"sha":"` + sha + `"`} {
		if !strings.Contains(raw, field) {
			t.Fatal(field, raw)
		}
	}
	if strings.Contains(raw, "baseline") {
		t.Fatal("document leaked")
	}
	archived := runReview("11", "-base", sha, "-sha", sha)
	if !strings.Contains(archived, `"current":false`) || !strings.Contains(archived, `"path":"sample.txt"`) || !strings.Contains(archived, `"directories":["docs/"]`) || strings.Contains(archived, "old content") {
		t.Fatal(archived)
	}
	without := runReview("12", "-part", "R1")
	if strings.Contains(without, "plan_check") || !strings.Contains(without, "Коммит не указан") {
		t.Fatal(without)
	}
	regular := runReview("12")
	if !strings.Contains(regular, "baseline") || strings.Contains(regular, "plan_check") {
		t.Fatal(regular)
	}
	for _, c := range []ReviewCmd{{Request: 12, Base: sha}, {Request: 12, SHA: sha}, {Request: 12, Part: "R3"}, {Request: 12, SHA: sha, Base: sha}, {Request: 13, Part: "R1"}, {Request: 99, Part: "R1"}} {
		if _, err := c.checkPlan(t.Context(), s); err == nil {
			t.Fatal("unexpected success", c)
		}
	}
	other := s
	other.Project = "other"
	c := ReviewCmd{Request: 12, Part: "R1", Base: sha, SHA: sha}
	if _, err := c.checkPlan(t.Context(), other); err == nil {
		t.Fatal("cross-project comparison")
	}
}
