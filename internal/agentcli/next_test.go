package agentcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestNextEmitsStackBaseAndPlanPathDrift(t *testing.T) {
	s, sha, git := pendingFixture(t)
	root := s.Repos[s.Project].Path
	s.Data.Rev = 812

	// 1. Accepted R1 + ready R2 -> next emits stack_base pointing to R1's branch and SHA.
	stackedTask := task{
		ID: "t-stack", Number: 343, Title: "P0 · Stacked task", Kind: "work",
		Repo: s.Project, Branch: "main", Plan: 1, Request: 10, Verdict: "approve", State: "results_due",
		Parts: []part{
			{Key: "R1", State: "accepted", Request: 11, Due: []string{s.Project}, Commits: map[string]string{s.Project: sha}, Paths: []string{"docs/a.md"}},
			{Key: "R2", State: "missing", Depends: []string{"R1"}, Paths: []string{"docs/a.md"}},
		},
		History: []review{{
			ID:       11,
			Plan:     1,
			Key:      "R1",
			Decision: "approve",
			Commits:  map[string]string{s.Project: sha},
			Checkout: &struct {
				Run    int64  `json:"run"`
				Branch string `json:"branch"`
				Base   string `json:"base"`
				Holder string `json:"holder,omitempty"`
			}{Run: 33, Branch: "export-csv"},
		}},
	}
	res, err := local(8791).projectNextCtx(t.Context(), s, stackedTask, nil)
	if err != nil {
		t.Fatalf("projectNextCtx stacked: %v", err)
	}
	if res["next"] != "prepare_result" {
		t.Fatalf("expected prepare_result, got %+v", res)
	}
	sb, ok := res["stack_base"].(*scheduleStackBase)
	if !ok || sb == nil || sb.Part != "R1" || sb.Branch != "export-csv" || sb.SHA != sha {
		t.Fatalf("expected stack_base for R2 pointing to R1 export-csv %s, got %+v", sha, res["stack_base"])
	}
	if !strings.Contains(sb.Command, "git worktree add") || !strings.Contains(sb.Command, "export-csv") {
		t.Fatalf("expected worktree command in stack_base: %+v", sb)
	}

	// 2. Rename a file on main -> next detects plan_path_drift before worktree start and switches to replan.
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "legacy.go"), []byte("package pkg\n\nfunc Legacy() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "pkg/legacy.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "feat: add legacy.go")
	git("mv", "pkg/legacy.go", "pkg/modern.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "refactor: rename legacy.go to modern.go")

	driftedTask := task{
		ID: "t-drift", Number: 344, Title: "P1 · Drifted path", Kind: "work",
		Repo: s.Project, Branch: "main", Plan: 1, Request: 12, Verdict: "approve", State: "results_due",
		Parts: []part{{Key: "R1", State: "missing", Paths: []string{"pkg/legacy.go"}}},
	}
	driftRes, err := local(8791).projectNextCtx(t.Context(), s, driftedTask, nil)
	if err != nil {
		t.Fatalf("projectNextCtx drift: %v", err)
	}
	if driftRes["next"] != "replan" {
		t.Fatalf("expected next=replan on drifted paths, got %+v", driftRes)
	}
	driftObj, ok := driftRes["plan_path_drift"].(object)
	if !ok || driftObj["drifted"] != true {
		t.Fatalf("expected plan_path_drift object, got %+v", driftRes["plan_path_drift"])
	}
	msg, _ := driftObj["message"].(string)
	if !strings.Contains(msg, "pkg/legacy.go -> pkg/modern.go") {
		t.Fatalf("expected rename mapping in plan_path_drift message, got %q", msg)
	}
	// Fail-closed: declared paths on task part must never be auto-expanded.
	if !slices.Equal(driftedTask.Parts[0].Paths, []string{"pkg/legacy.go"}) {
		t.Fatalf("task paths were unexpectedly mutated: %v", driftedTask.Parts[0].Paths)
	}
}

func TestNextShowsLiveMergeCheckWarnings(t *testing.T) {
	const payload = `{"data":{"tasks":[{"number":482,"state":"plan_review","merge_check_warnings":[{"code":"merge_check_unavailable","part":"R2","path":"~/.vernier/merge-checks/project.json","message":"Missing current scenario"}]}]}}`
	var snapshot state
	if err := json.Unmarshal([]byte(payload), &snapshot); err != nil {
		t.Fatal(err)
	}
	task := snapshot.Data.Tasks[0]
	out, err := local(8791).projectNext(snapshot, task, nil)
	if err != nil || out["next"] != "wait_plan" {
		t.Fatalf("next: %+v, %v", out, err)
	}
	if diff := cmp.Diff(task.MergeCheckWarnings, out["warnings"]); diff != "" {
		t.Fatalf("warnings (-want +got):\n%s", diff)
	}
	task.MergeCheckWarnings = nil
	out, err = local(8791).projectNext(snapshot, task, nil)
	if _, exists := out["warnings"]; err != nil || exists {
		t.Fatalf("warnings remained after configuration refresh: %+v, %v", out, err)
	}
}

func TestNextCompactOmitsDuplicateLongFieldsAndPreservesDecisionState(t *testing.T) {
	s, sha, _ := pendingFixture(t)
	s.Data.Rev = 900
	tk := task{
		ID: "t541", Number: 541, Title: "P1: Compact next regression test with long title " + strings.Repeat("x", 90),
		Kind: "work", Repo: s.Project, Branch: "main", Plan: 1, Request: 10, Verdict: "approve", State: "results_due",
		Parts: []part{
			{Key: "R1", State: "accepted", Request: 11, Due: []string{s.Project}, Commits: map[string]string{s.Project: sha}, Paths: []string{"a.go", "b.go", "c.go", "d.go", "e.go"}},
			{Key: "R2", State: "missing", Depends: []string{"R1"}, Paths: []string{"f.go", "g.go", "h.go", "i.go"}},
		},
		Runs: []binding{{ID: 7, Plan: 1, Part: "R2", Root: "/very/long/worktree/path", Branch: "vrn-541-r2", Base: sha, Holder: "sol-1"}},
	}

	full, err := local(8791).projectNextCtx(t.Context(), s, tk, object{"root": "/very/long/worktree/path", "branch": "vrn-541-r2", "head": sha, "dirty": false, "staged": false})
	if err != nil {
		t.Fatalf("projectNextCtx: %v", err)
	}
	comp := compactNextOutput(full)
	if comp["compact"] != true || comp["next"] != full["next"] || comp["resume"] != full["resume"] || comp["holder"] != "sol-1" {
		t.Fatalf("compact next lost core decision fields: full=%+v comp=%+v", full, comp)
	}
	if _, hasPlanURL := comp["plan_url"]; hasPlanURL {
		t.Fatalf("compact next must omit redundant plan_url: %+v", comp)
	}
	parts, _ := comp["parts"].([]object)
	if len(parts) != 2 || parts[0]["paths_count"] != 5 || parts[1]["paths_count"] != 4 {
		t.Fatalf("compact next must replace parts[].paths with paths_count: %+v", parts)
	}
	if _, hasPaths := parts[0]["paths"]; hasPaths {
		t.Fatalf("compact next must omit parts[].paths: %+v", parts[0])
	}
	chk, _ := comp["checkout"].(object)
	if _, hasRoot := chk["root"]; hasRoot || chk["branch"] != "vrn-541-r2" {
		t.Fatalf("compact next checkout should omit root and keep branch: %+v", chk)
	}
	fullRaw, _ := json.Marshal(full)
	compRaw, _ := json.Marshal(comp)
	if len(compRaw) >= len(fullRaw) {
		t.Fatalf("expected compact next (%dB) smaller than full next (%dB)", len(compRaw), len(fullRaw))
	}
}

func TestNextResultPriorityAndPublicHandoffQuestions(t *testing.T) {
	c := local(8791)
	var s state
	published, hidden := false, true
	q := letter{ID: 8, Task: "t", Options: []string{"yes"}, Title: "question", Private: &published}
	for i := range 6 {
		other := q
		other.ID = int64(i + 10)
		switch i {
		case 0:
			other.Private = &hidden
		case 1:
			other.Private = nil
		case 2:
			other.Obsolete = true
		case 3:
			other.Answer = "yes"
		case 4:
			other.Task = "other"
		case 5:
			other.Options = nil
		}
		s.Data.Letters = append(s.Data.Letters, other)
	}
	p := part{Key: "R1", State: "missing"}
	u := binding{ID: 42, Part: p.Key, Root: "repo", Branch: "topic", Holder: "alice"}
	item := task{ID: "t", State: "results_due", Verdict: "approve", Parts: []part{p}, Runs: []binding{u}}
	checkout := object{"root": u.Root, "branch": u.Branch}
	for _, public := range []bool{false, true} {
		if public {
			s.Data.Letters = append(s.Data.Letters, q)
		}
		n, err := c.projectNext(s, item, checkout)
		if err != nil || n["resume"] != u.ID || n["holder"] != u.Holder {
			t.Fatalf("resume: %v %v", n, err)
		}
		h := c.buildHandoffBrief(s, item, u, p, "bob", nil, nil, "")
		qs := h["blockers"].(object)["questions"].([]object)
		if !public {
			if n["next"] != "resume" || n["questions"] != nil || qs == nil || len(qs) > 0 {
				t.Fatal(n, qs)
			}
			continue
		}
		link := c.link("msg", q.ID)
		if n["next"] != "review_questions" {
			t.Fatalf("next = %v, want review_questions", n["next"])
		}
		if diff := cmp.Diff([]object{{"letter": q.ID, "url": link}}, n["questions"]); diff != "" {
			t.Fatalf("questions (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]object{{"letter": q.ID, "url": link, "title": q.Title}}, qs); diff != "" {
			t.Fatalf("questions with titles (-want +got):\n%s", diff)
		}
	}
}
