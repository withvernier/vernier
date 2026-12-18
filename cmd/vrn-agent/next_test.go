package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNextSteps(t *testing.T) {
	c := local(8791)
	var s state
	if e := json.Unmarshal([]byte(sample), &s); e != nil {
		t.Fatal(e)
	}
	item := s.Data.Tasks[0]
	item.Parts = append(item.Parts, part{Key: "R2", State: "review", Request: 10})
	for _, pair := range [][2]string{{"needs_plan", "plan"}, {"plan_review", "wait_plan"}, {"plan_return", "plan"}, {"results_due", "prepare_result"}, {"merge_due", "developer_merge"}, {"evidence_complete", "done"}, {"checks_due", "checks"}, {"unknown", "inspect"}} {
		item.State = pair[0]
		r, e := c.next(t.Context(), s, item)
		if e != nil || r["next"] != pair[1] || r["questions"] != nil {
			t.Fatalf("%v %v", r, e)
		}
		if item.State == "results_due" && (fmt.Sprint(r["parts_due"]) != "[R1]" || fmt.Sprint(r["reviews"]) != "[10]") {
			t.Fatal(r)
		}
	}
	item.State = "results_due"
	item.Parts[0].State = "accepted"
	r, e := c.next(t.Context(), s, item)
	if e != nil || r["next"] != "wait_result" {
		t.Fatal(r, e)
	}
	item.Parts[0].State = "stale"
	s.Data.Letters[1].Answer = ""
	r, e = c.next(t.Context(), s, item)
	if e != nil || r["next"] != "review_questions" {
		t.Fatal(r, e)
	}
}
func TestThreadReadBoundary(t *testing.T) {
	c := local(8791)
	var s state
	if e := json.Unmarshal([]byte(sample), &s); e != nil {
		t.Fatal(e)
	}
	for i := range s.Data.Letters[:3] {
		s.Data.Letters[i].Thread = "one"
	}
	s.Data.Letters[1].Parent = 21
	s.Data.Letters[2].Parent = 22
	if _, e := c.thread(s, 21); e == nil {
		t.Fatal("private message accessible")
	}
	r, e := c.thread(s, 22)
	if e != nil {
		t.Fatal(e)
	}
	rows := r["messages"].([]object)
	if len(rows) != 2 || rows[0]["parent"] != nil || rows[1]["parent"] != int64(22) {
		t.Fatal(rows)
	}
}
func TestAgentEntryAndSearch(t *testing.T) {
	port := fixture(t, nil)
	var buf strings.Builder
	if e := run(context.Background(), []string{"agent", "-port", port, "next", "VRN-103"}, strings.NewReader(""), &buf); e != nil || !strings.Contains(buf.String(), "wait_plan") {
		t.Fatal(e, buf.String())
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if string(raw) != `{"query":"worktree"}` || r.URL.Path != "/api/search" || r.Method != "POST" {
			t.Errorf("wrong request %s %s %s", r.Method, r.URL.Path, raw)
		}
		fmt.Fprint(w, `{
			"available": true,
			"status": "ok",
			"scope": "viking://resources/git/demo/",
			"backend": "ctx_hub",
			"mode": "semantic",
			"reason": "Найдены совпадения через векторный (семантический) поиск CTX Hub.",
			"hits": [{"URI":"viking://resources/git/demo/docs/adr/ADR-0003-worktree-boundary.md","Title":"ADR-0003","Verification":"verified","Digest":"test-digest","Body":"must-not-leak"}],
			"git_ref": {
				"branch": "main",
				"sha": "0123456789abcdef0123456789abcdef01234567",
				"status": "verified",
				"refs": [{"uri":"viking://resources/git/demo/docs/adr/ADR-0003-worktree-boundary.md","path":"docs/adr/ADR-0003-worktree-boundary.md","adr":"ADR-0003","branch":"main","sha":"0123456789abcdef0123456789abcdef01234567","status":"verified","verified":true}]
			}
		}`)
	}))
	defer srv.Close()
	out, e := invoke(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "search worktree")
	if e != nil || !strings.Contains(out, "ADR-0003-worktree-boundary.md") || !strings.Contains(out, `"mode":"semantic"`) || !strings.Contains(out, `"adr":"ADR-0003"`) || !strings.Contains(out, `"Verification":"verified"`) || !strings.Contains(out, "test-digest") || strings.Contains(out, "must-not-leak") {
		t.Fatal(e, out)
	}
}

func TestSearchDiagnosticsScenarios(t *testing.T) {
	cases := []struct {
		name       string
		query      string
		statusCode int
		body       string
		wantStatus string
		wantMode   string
		wantAvail  bool
		wantSubstr string
	}{
		{
			name:       "no_matches",
			query:      "absent",
			statusCode: 200,
			body:       `{"available":true,"status":"no_matches","scope":"viking://resources/git/demo/","backend":"openviking","mode":"semantic","reason":"Совпадений нет.","hits":[]}`,
			wantStatus: "no_matches",
			wantMode:   "semantic",
			wantAvail:  true,
		},
		{
			name:       "text_fallback",
			query:      "inbox",
			statusCode: 200,
			body:       `{"available":true,"status":"ok","scope":"viking://resources/git/demo/","backend":"ctx_hub","mode":"text_fallback","limitation":"CTX Hub выполнил резервный текстовый поиск.","hits":[{"URI":"viking://resources/git/demo/a.md"}]}`,
			wantStatus: "ok",
			wantMode:   "text_fallback",
			wantAvail:  true,
			wantSubstr: "резервный текстовый",
		},
		{
			name:       "undisclosed_from_hub",
			query:      "inbox",
			statusCode: 200,
			body:       `{"available":true,"status":"ok","scope":"viking://resources/git/demo/","backend":"ctx_hub","mode":"undisclosed","limitation":"CTX Hub не раскрыл способ поиска в ответе.","hits":[{"URI":"viking://resources/git/demo/a.md"}]}`,
			wantStatus: "ok",
			wantMode:   "undisclosed",
			wantAvail:  true,
			wantSubstr: "не раскрыл способ поиска",
		},
		{
			name:       "unconfigured",
			query:      "inbox",
			statusCode: 501,
			body:       `{"available":false,"status":"unconfigured","reason":"Поиск не настроен.","limitation":"Настройте OpenViking или CTX Hub.","hits":[]}`,
			wantStatus: "unconfigured",
			wantAvail:  false,
			wantSubstr: "Поиск не настроен",
		},
		{
			name:       "index_unavailable",
			query:      "inbox",
			statusCode: 503,
			body:       `{"available":false,"status":"index_unavailable","scope":"viking://resources/git/demo/","backend":"openviking","reason":"Индекс поиска недоступен.","hits":[]}`,
			wantStatus: "index_unavailable",
			wantAvail:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/search" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.statusCode)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
			out, err := invoke(port, "search "+tc.query)
			if err != nil {
				t.Fatalf("invoke failed: %v", err)
			}
			var got object
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if got["status"] != tc.wantStatus || got["available"] != tc.wantAvail {
				t.Fatalf("unexpected status/avail: %+v", got)
			}
			if tc.wantMode != "" && got["mode"] != tc.wantMode {
				t.Fatalf("got mode %v, want %q", got["mode"], tc.wantMode)
			}
			if tc.wantSubstr != "" && !strings.Contains(out, tc.wantSubstr) {
				t.Fatalf("output missing %q: %s", tc.wantSubstr, out)
			}
		})
	}

	assertSearchValidationAndLegacyFallback(t)
}

func assertSearchValidationAndLegacyFallback(t *testing.T) {
	t.Helper()
	t.Run("bad_query rejected locally without hitting server", func(t *testing.T) {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(500)
		}))
		defer srv.Close()
		var buf strings.Builder
		port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
		if err := run(t.Context(), []string{"-port", port, "search", "   "}, strings.NewReader(""), &buf); err != nil {
			t.Fatal(err)
		}
		if called || !strings.Contains(buf.String(), `"status":"bad_query"`) {
			t.Fatalf("called=%v out=%s", called, buf.String())
		}
	})

	t.Run("legacy /api/find fallback marks mode undisclosed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/search":
				w.WriteHeader(http.StatusNotFound)
			case "/api/find":
				fmt.Fprint(w, `[{"URI":"viking://resources/git/demo/file.md"}]`)
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		}))
		defer srv.Close()
		out, err := invoke(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "search legacy")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, `"mode":"undisclosed"`) || !strings.Contains(out, "file.md") {
			t.Fatalf("unexpected legacy fallback output: %s", out)
		}
	})
}

func TestBriefGroupsGit(t *testing.T) {
	var s state
	for i, sha := range []string{"abc", "abc", "def"} {
		p := part{State: "accepted", Commits: map[string]string{"repo": sha}, Due: []string{"repo"}}
		s.Data.Tasks = append(s.Data.Tasks, task{Number: int64(i + 1), State: "merge_due", Repo: "repo", Branch: "main", Parts: []part{p, p}})
	}
	raw, _ := json.Marshal(local(8791).brief(s))
	var got struct {
		Merges []struct {
			SHA   string
			Tasks []string
		}
		Tasks []struct{ Pending []string }
	}
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Merges) != 2 || got.Merges[0].SHA != "abc" || fmt.Sprint(got.Merges[0].Tasks) != "[VRN-1 VRN-2]" || len(got.Tasks[0].Pending) != 0 {
		t.Fatal(string(raw))
	}
}

func TestBriefUsesServerIntegrations(t *testing.T) {
	var s state
	s.Merges = []object{{"sha": "tip", "commits": []string{"tip", "ancestor"}, "tasks": []string{"VRN-102", "VRN-107"}}}
	b := local(8791).brief(s)
	groups := b["merges"].([]object)
	if len(groups) != 1 || groups[0]["url"] != "http://127.0.0.1:8791/#git-tip" || fmt.Sprint(groups[0]["tasks"]) != "[VRN-102 VRN-107]" {
		t.Fatal(groups)
	}
}

func TestParticipationBelongsToActions(t *testing.T) {
	var s state
	if err := json.Unmarshal([]byte(sample), &s); err != nil {
		t.Fatal(err)
	}
	c := local(8791)
	s.Data.Letters[1].Answer = ""
	s.Data.Tasks = append(s.Data.Tasks, task{Number: 104, State: "merge_due"})
	b := c.brief(s)
	want := participation{"clarify": "L1", "proposal": "L2", "review": "L2", "merge": "L4", "verify_git": "L0"}
	if !maps.Equal(b["participation"].(participation), want) {
		t.Fatal(b)
	}
	out, err := c.next(t.Context(), s, s.Data.Tasks[1])
	if err != nil || !maps.Equal(out["participation"].(participation), participation{"review": "L2"}) {
		t.Fatal(out, err)
	}
	s.Data.Letters[1].Obsolete = true
	if _, ok := c.brief(s)["participation"].(participation)["clarify"]; ok {
		t.Fatal("obsolete or private question included")
	}
	for _, project := range []string{"local", ""} {
		s.Project = project
		out, err := c.next(t.Context(), s, s.Data.Tasks[2])
		want := participation{"merge": "L4"}
		if project != "" {
			want["verify_git"] = "L0"
		}
		if err != nil || !maps.Equal(out["participation"].(participation), want) {
			t.Fatal(out, err)
		}
	}
}
