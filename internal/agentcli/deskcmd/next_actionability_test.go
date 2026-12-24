package deskcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func TestNextActionabilityMixedPartsAndPagination(t *testing.T) {
	baseState := state{TaskPrefix: "DEMO"}
	baseState.Data.Rev = 41
	mixedTask := task{
		ID: "task-mixed", Number: 7, Kind: "work", Title: "Mixed parts",
		Repo: "repo-a", Branch: "main", Plan: 1, Request: 5, Verdict: "approve", State: "results_due",
		Parts: []part{
			{Key: "R1", State: "accepted", Request: 9, Paths: []string{"a.go"}},
			{Key: "R2", State: "review", Request: 10, Paths: []string{"b.go"}},
			{Key: "R3", State: "missing", Paths: []string{"c.go"}},
		},
	}

	t.Run("paginated server chooses review over ready part", func(t *testing.T) {
		srv := newActionabilityTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Get("repo") != "repo-a" || q.Get("include_closed") != "false" || q.Get("limit") != "100" {
				t.Errorf("unexpected query: %s", r.URL.RawQuery)
			}
			var items []object
			switch q.Get("offset") {
			case "0":
				for i := range 100 {
					items = append(items, object{
						"task_id": fmt.Sprintf("other-%d", i),
						"group":   "other",
						"phase":   "running",
						"reason":  "active_run",
					})
				}
			case "100":
				items = append(items, object{
					"task_id":      "task-mixed",
					"number":       7,
					"code":         "DEMO-7",
					"lifecycle":    "open",
					"primary_part": "R2",
					"group":        "other",
					"phase":        "review",
					"reason":       "result_review_due",
					"owner":        object{"kind": "human", "id": "lead"},
					"secondary_parts": []object{
						{"part": "R3", "group": "other", "phase": "ready", "reason": "part_ready", "owner": object{"kind": "agent", "id": "agent-1"}},
						{"part": "R1", "group": "past", "phase": "done", "reason": "evidence_complete", "owner": object{"kind": "none"}, "completion": object{"accepted": true}},
					},
				})
			default:
				t.Errorf("unexpected offset: %s", q.Get("offset"))
			}
			_ = json.NewEncoder(w).Encode(object{
				"items": items, "counts": object{"mine": 0, "other": 101, "past": 0}, "rev": 42,
			})
		})
		defer srv.Close()

		c := testActionabilityClient(srv.URL)
		out, err := nextWithOptions(c, t.Context(), baseState, mixedTask, false)
		if err != nil {
			t.Fatalf("nextWithOptions: %v", err)
		}
		if out["rev"] != int64(42) || out["next"] != "wait_result" {
			t.Fatalf("got rev=%v next=%v, want rev=42 next=wait_result", out["rev"], out["next"])
		}
		if !slices.Equal(out["parts_due"].([]string), []string{"R3"}) {
			t.Fatalf("parts_due = %v, want [R3]", out["parts_due"])
		}
		if !slices.Equal(out["reviews"].([]int64), []int64{10}) {
			t.Fatalf("reviews = %v, want [10]", out["reviews"])
		}
		act, ok := out["actionability"].(nextTaskActionability)
		if !ok || act.PrimaryPart != "R2" || act.Reason != "result_review_due" || len(act.SecondaryParts) != 2 {
			t.Fatalf("unexpected actionability: %+v", out["actionability"])
		}
	})

	t.Run("server chooses mine ready part", func(t *testing.T) {
		srv := newActionabilityTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(object{
				"items": []object{{
					"task_id":           "task-mixed",
					"lifecycle":         "open",
					"primary_part":      "R3",
					"group":             "mine",
					"phase":             "ready",
					"primary_action":    "start",
					"available_actions": []string{"start"},
					"reason":            "part_ready",
					"owner":             object{"kind": "agent", "id": "agent-1"},
				}},
				"counts": object{"mine": 1, "other": 0, "past": 0},
				"rev":    43,
			})
		})
		defer srv.Close()

		out, err := nextWithOptions(testActionabilityClient(srv.URL), t.Context(), baseState, mixedTask, false)
		if err != nil {
			t.Fatalf("nextWithOptions: %v", err)
		}
		if out["rev"] != int64(43) || out["next"] != "prepare_result" {
			t.Fatalf("got rev=%v next=%v, want rev=43 next=prepare_result", out["rev"], out["next"])
		}
	})
}

func TestNextActionabilityActiveRunCheckout(t *testing.T) {
	baseState := state{TaskPrefix: "DEMO"}
	baseState.Data.Rev = 41
	activeTask := task{
		ID: "task-mixed", Number: 7, Kind: "work", Title: "Mixed parts",
		Repo: "repo-a", Branch: "main", Plan: 1, Request: 5, Verdict: "approve", State: "results_due",
		Parts: []part{
			{Key: "R1", State: "accepted", Request: 9, Paths: []string{"a.go"}},
			{Key: "R2", State: "review", Request: 10, Paths: []string{"b.go"}},
			{Key: "R3", State: "missing", Paths: []string{"c.go"}},
		},
		Runs: []binding{
			{ID: 77, Plan: 1, Part: "R3", Root: "/wt/r3", Branch: "feat/r3", Holder: "agent-1"},
		},
	}
	step := nextTaskActionability{
		TaskID:      "task-mixed",
		Lifecycle:   "open",
		PrimaryPart: "R3",
		nextActionabilityStep: nextActionabilityStep{
			Group:         "mine",
			Phase:         "running",
			PrimaryAction: "submit",
			Reason:        "active_run",
		},
	}
	proj := &nextActionabilityProjection{rev: 44, step: step}
	c := deskclient.Local(8791)

	resumed, err := projectNextWithActionability(c, t.Context(), baseState, activeTask, object{"root": "/wt/r3", "branch": "feat/r3"}, proj)
	if err != nil {
		t.Fatalf("resume projection: %v", err)
	}
	if resumed["next"] != "resume" || resumed["resume"] != int64(77) || resumed["holder"] != "agent-1" || resumed["rev"] != int64(44) {
		t.Fatalf("unexpected resume output: %+v", resumed)
	}

	located, err := projectNextWithActionability(c, t.Context(), baseState, activeTask, object{"root": "/wt/other", "branch": "main"}, proj)
	if err != nil {
		t.Fatalf("locate projection: %v", err)
	}
	if located["next"] != "locate_checkout" || located["resume"] != nil {
		t.Fatalf("unexpected locate_checkout output: %+v", located)
	}
}

func TestNextActionabilityCancelledAndSuperseded(t *testing.T) {
	published := false
	s := state{Project: "demo", TaskPrefix: "DEMO"}
	s.Data.Rev = 50
	s.Data.Letters = []letter{
		{ID: 8, Task: "task-cancel", Options: []string{"yes"}, Title: "Still open?", Private: &published},
	}

	t.Run("cancelled found in past after active scan", func(t *testing.T) {
		// Task snapshot still says results_due, but Desk already cancelled it in group=past.
		tk := task{
			ID: "task-cancel", Number: 9, Kind: "work", Title: "Cancelled task",
			State: "results_due", Verdict: "approve",
			Parts: []part{{Key: "R1", State: "missing", Paths: []string{"a.go"}}},
		}
		srv := newActionabilityTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			switch {
			case q.Get("include_closed") == "false":
				_ = json.NewEncoder(w).Encode(object{
					"items":  []object{},
					"counts": object{"mine": 0, "other": 0, "past": 1},
					"rev":    51,
				})
			case q.Get("group") == "past":
				_ = json.NewEncoder(w).Encode(object{
					"items": []object{{
						"task_id":   "task-cancel",
						"lifecycle": "cancelled",
						"group":     "past",
						"phase":     "done",
						"reason":    "cancelled",
						"owner":     object{"kind": "none"},
					}},
					"counts": object{"mine": 0, "other": 0, "past": 1},
					"rev":    51,
				})
			default:
				t.Errorf("unexpected query: %s", r.URL.RawQuery)
				http.NotFound(w, r)
			}
		})
		defer srv.Close()

		out, err := nextWithOptions(testActionabilityClient(srv.URL), t.Context(), s, tk, false)
		if err != nil {
			t.Fatalf("nextWithOptions: %v", err)
		}
		if out["rev"] != int64(51) || out["next"] != "done" {
			t.Fatalf("got rev=%v next=%v, want rev=51 next=done", out["rev"], out["next"])
		}
		if out["parts_due"] != nil || out["resume"] != nil || out["stack_base"] != nil || out["plan_path_drift"] != nil {
			t.Fatalf("cancelled task must not expose active work fields: %+v", out)
		}
		if out["questions"] == nil {
			t.Fatalf("expected open questions preserved for visibility: %+v", out)
		}
		act := out["actionability"].(nextTaskActionability)
		if act.Lifecycle != "cancelled" || act.Group != "past" || act.Reason != "cancelled" {
			t.Fatalf("unexpected cancelled actionability: %+v", act)
		}
	})

	t.Run("superseded starts directly in past bucket", func(t *testing.T) {
		tk := task{ID: "task-sup", Number: 10, Kind: "work", State: "superseded", ClosedStatus: "superseded"}
		calls := 0
		srv := newActionabilityTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.URL.Query().Get("group") != "past" {
				t.Errorf("expected direct group=past query, got %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(object{
				"items": []object{{
					"task_id":   "task-sup",
					"lifecycle": "superseded",
					"group":     "past",
					"phase":     "done",
					"reason":    "superseded",
				}},
				"counts": object{"mine": 0, "other": 0, "past": 1},
				"rev":    52,
			})
		})
		defer srv.Close()

		out, err := nextWithOptions(testActionabilityClient(srv.URL), t.Context(), s, tk, false)
		if err != nil {
			t.Fatalf("nextWithOptions: %v", err)
		}
		if calls != 1 || out["rev"] != int64(52) || out["next"] != "done" {
			t.Fatalf("calls=%d rev=%v next=%v", calls, out["rev"], out["next"])
		}
	})
}

func TestNextActionabilityRevisionChangeAndFallback(t *testing.T) {
	s := state{Project: "demo", TaskPrefix: "DEMO"}
	s.Data.Rev = 41
	tk := task{
		ID: "task-fb", Number: 11, Kind: "work", Title: "Fallback task",
		State: "results_due", Verdict: "approve",
		Parts: []part{
			{Key: "R1", State: "missing", Paths: []string{"a.go"}},
			{Key: "R2", State: "review", Request: 20, Paths: []string{"b.go"}},
		},
	}

	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name:    "missing endpoint",
			handler: http.NotFound,
		},
		{
			name: "invalid json payload",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"unrecognized":"response"}`)
			},
		},
		{
			name: "revision changes between pages",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("offset") == "0" {
					_, _ = io.WriteString(w, `{"items":[{"task_id":"other-1","group":"other","phase":"running","reason":"active_run"}],"counts":{"mine":0,"other":2,"past":0},"rev":41}`)
					return
				}
				_, _ = io.WriteString(w, `{"items":[{"task_id":"task-fb","group":"other","phase":"review","reason":"result_review_due"}],"counts":{"mine":0,"other":2,"past":0},"rev":42}`)
			},
		},
		{
			name: "revision changes between active and past",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("group") == "past" {
					_, _ = io.WriteString(w, `{"items":[{"task_id":"task-fb","lifecycle":"cancelled","group":"past","phase":"done","reason":"cancelled"}],"counts":{"mine":0,"other":0,"past":1},"rev":42}`)
					return
				}
				_, _ = io.WriteString(w, `{"items":[],"counts":{"mine":0,"other":0,"past":1},"rev":41}`)
			},
		},
		{
			name: "empty page before total",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"items":[],"counts":{"mine":1,"other":0,"past":0},"rev":41}`)
			},
		},
		{
			name: "invalid phase in matched item",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"items":[{"task_id":"task-fb","group":"mine","phase":"bogus","reason":"part_ready"}],"counts":{"mine":1,"other":0,"past":0},"rev":41}`)
			},
		},
		{
			name: "task absent from projection",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"items":[{"task_id":"other-1","group":"other","phase":"running","reason":"active_run"}],"counts":{"mine":0,"other":1,"past":0},"rev":41}`)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newActionabilityTestServer(t, tc.handler)
			defer srv.Close()

			out, err := nextWithOptions(testActionabilityClient(srv.URL), t.Context(), s, tk, false)
			if err != nil {
				t.Fatalf("nextWithOptions fallback failed: %v", err)
			}
			if out["rev"] != int64(41) || out["next"] != "prepare_result" {
				t.Fatalf("fallback got rev=%v next=%v, want rev=41 next=prepare_result", out["rev"], out["next"])
			}
			if _, hasAct := out["actionability"]; hasAct {
				t.Fatalf("fallback must not attach actionability: %+v", out["actionability"])
			}
		})
	}
}

func initActionabilityTestRepo(t *testing.T) (string, string, string, func(...string) string) {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "a.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "docs/a.md")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "init")
	baseSHA := git("rev-parse", "HEAD")

	git("switch", "-c", "feat/r1")
	if err := os.WriteFile(filepath.Join(root, "docs", "a.md"), []byte("r1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "docs/a.md")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "feat: r1")
	r1SHA := git("rev-parse", "HEAD")
	git("switch", "main")
	return root, baseSHA, r1SHA, git
}

func TestNextActionabilityPreflightQuestionsAndCompact(t *testing.T) {
	root, baseSHA, r1SHA, git := initActionabilityTestRepo(t)
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	s := state{
		Project:    "demo",
		TaskPrefix: "DEMO",
		Repos:      map[string]struct{ Path, Branch string }{"demo": {Path: root, Branch: "main"}},
	}
	s.Data.Rev = 80
	stackedTask := task{
		ID: "t-stack", Number: 343, Title: "P0 · Stacked task " + strings.Repeat("x", 90), Kind: "work",
		Repo: "demo", Branch: "main", Plan: 1, Request: 10, Verdict: "approve", State: "results_due",
		Parts: []part{
			{Key: "R1", State: "accepted", Request: 11, Due: []string{"demo"}, Commits: map[string]string{"demo": r1SHA}, Paths: []string{"docs/a.md", "docs/b.md", "docs/c.md", "docs/d.md"}},
			{Key: "R2", State: "missing", Depends: []string{"R1"}, Paths: []string{"docs/a.md", "docs/e.md", "docs/f.md", "docs/g.md"}},
		},
		History: []review{{
			ID: 11, Plan: 1, Key: "R1", Decision: "approve",
			Commits: map[string]string{"demo": r1SHA},
			Checkout: &struct {
				Run    int64  `json:"run"`
				Branch string `json:"branch"`
				Base   string `json:"base"`
				Holder string `json:"holder,omitempty"`
			}{Run: 33, Branch: "feat/r1", Base: baseSHA},
		}},
	}

	srv := newActionabilityTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(object{
			"items": []object{
				{"task_id": "t-stack", "lifecycle": "open", "primary_part": "R2", "group": "mine", "phase": "ready", "primary_action": "start", "reason": "part_ready"},
				{"task_id": "t-drift", "lifecycle": "open", "primary_part": "R1", "group": "mine", "phase": "ready", "primary_action": "start", "reason": "part_ready"},
			},
			"counts": object{"mine": 2, "other": 0, "past": 0},
			"rev":    88,
		})
	})
	defer srv.Close()
	c := testActionabilityClient(srv.URL)

	// 1. Stack base + checkout + compact output.
	full, err := nextWithOptions(c, t.Context(), s, stackedTask, false)
	if err != nil {
		t.Fatalf("nextWithOptions full: %v", err)
	}
	if full["rev"] != int64(88) || full["next"] != "prepare_result" || full["checkout"] == nil {
		t.Fatalf("unexpected full output: %+v", full)
	}
	sb, ok := full["stack_base"].(*scheduleStackBase)
	if !ok || sb == nil || sb.Part != "R1" || sb.Branch != "feat/r1" || sb.SHA != r1SHA {
		t.Fatalf("expected stack_base for R2 -> R1, got %+v", full["stack_base"])
	}
	comp, err := nextWithOptions(c, t.Context(), s, stackedTask, true)
	if err != nil {
		t.Fatalf("nextWithOptions compact: %v", err)
	}
	if comp["compact"] != true || comp["rev"] != int64(88) || comp["next"] != "prepare_result" {
		t.Fatalf("unexpected compact output: %+v", comp)
	}
	if _, hasPlanURL := comp["plan_url"]; hasPlanURL {
		t.Fatalf("compact output must omit plan_url: %+v", comp)
	}
	fullRaw, _ := json.Marshal(full)
	compRaw, _ := json.Marshal(comp)
	if len(compRaw) >= len(fullRaw) {
		t.Fatalf("expected compact (%dB) smaller than full (%dB)", len(compRaw), len(fullRaw))
	}

	// 2. Open public question overrides prepare_result -> review_questions.
	published := false
	sWithQ := s
	sWithQ.Data.Letters = []letter{{ID: 15, Task: "t-stack", Options: []string{"A", "B"}, Title: "Pick one", Private: &published}}
	qOut, err := nextWithOptions(c, t.Context(), sWithQ, stackedTask, false)
	if err != nil {
		t.Fatalf("nextWithOptions with question: %v", err)
	}
	if qOut["next"] != "review_questions" || qOut["rev"] != int64(88) || qOut["questions"] == nil {
		t.Fatalf("expected review_questions with open question, got %+v", qOut)
	}

	// 3. Plan path drift switches prepare_result -> replan.
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "old.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "pkg/old.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "add old.go")
	git("mv", "pkg/old.go", "pkg/new.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "rename old.go to new.go")

	driftedTask := task{
		ID: "t-drift", Number: 344, Title: "Drifted", Kind: "work",
		Repo: "demo", Branch: "main", Plan: 1, Request: 12, Verdict: "approve", State: "results_due",
		Parts: []part{{Key: "R1", State: "missing", Paths: []string{"pkg/old.go"}}},
	}
	driftOut, err := nextWithOptions(c, t.Context(), s, driftedTask, false)
	if err != nil {
		t.Fatalf("nextWithOptions drift: %v", err)
	}
	if driftOut["next"] != "replan" || driftOut["rev"] != int64(88) {
		t.Fatalf("expected replan on drift, got next=%v rev=%v", driftOut["next"], driftOut["rev"])
	}
	driftObj, ok := driftOut["plan_path_drift"].(object)
	if !ok || driftObj["drifted"] != true {
		t.Fatalf("expected plan_path_drift object, got %+v", driftOut["plan_path_drift"])
	}
}

func TestNextActionabilityReasonMapping(t *testing.T) {
	unauthorizedTask := task{
		Parts: []part{{
			Key:      "R1",
			State:    "missing",
			Critical: &deskclient.CriticalRef{Status: "unauthorized"},
		}},
	}
	cases := []struct {
		name         string
		task         task
		step         nextTaskActionability
		hasResume    bool
		hasQuestions bool
		want         string
	}{
		{name: "plan_due", step: nextTaskActionability{nextActionabilityStep: nextActionabilityStep{Phase: "plan", Reason: "plan_due"}}, want: "plan"},
		{name: "plan_returned", step: nextTaskActionability{nextActionabilityStep: nextActionabilityStep{Phase: "rework", Reason: "plan_returned"}}, want: "plan"},
		{name: "plan_review_due", step: nextTaskActionability{nextActionabilityStep: nextActionabilityStep{Phase: "review", Reason: "plan_review_due"}}, want: "wait_plan"},
		{name: "result_review_due", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "review", Reason: "result_review_due"}}, want: "wait_result"},
		{name: "critical_review_due", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "review", Reason: "critical_review_due"}}, want: "wait_critical"},
		{name: "critical_returned", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "rework", Reason: "critical_returned"}}, want: "request_critical"},
		{name: "critical_renewal_due", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "blocked", Reason: "critical_renewal_due"}}, want: "request_critical"},
		{name: "critical_unauthorized", task: unauthorizedTask, step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "blocked", Reason: "critical_unavailable"}}, want: "check_authority"},
		{name: "critical_unknown", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "blocked", Reason: "critical_unavailable"}}, want: "inspect"},
		{name: "checks_due", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "blocked", Reason: "checks_due"}}, want: "checks"},
		{name: "merge_due", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "merge", Reason: "merge_due"}}, want: "developer_merge"},
		{name: "evidence_complete", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "done", Reason: "evidence_complete"}}, want: "done"},
		{name: "dependency_due", step: nextTaskActionability{PrimaryPart: "R2", nextActionabilityStep: nextActionabilityStep{Phase: "blocked", Reason: "dependency_due"}}, want: "inspect"},
		{name: "dependency_due_with_questions", step: nextTaskActionability{PrimaryPart: "R2", nextActionabilityStep: nextActionabilityStep{Phase: "blocked", Reason: "dependency_due"}}, hasQuestions: true, want: "review_questions"},
		{name: "part_rework_due", step: nextTaskActionability{PrimaryPart: "R1", nextActionabilityStep: nextActionabilityStep{Phase: "rework", Reason: "part_rework_due"}}, want: "prepare_result"},
		{name: "unknown_task_state", step: nextTaskActionability{nextActionabilityStep: nextActionabilityStep{Phase: "blocked", Reason: "unknown_task_state"}}, want: "inspect"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nextStepFromActionability(tc.task, tc.step, tc.hasResume, tc.hasQuestions)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func newActionabilityTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/actionability" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
}

func testActionabilityClient(baseURL string) deskclient.Client {
	return deskclient.Client{
		Origin: baseURL,
		HTTP:   http.DefaultClient,
	}
}
