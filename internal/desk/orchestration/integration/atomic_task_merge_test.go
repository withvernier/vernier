package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/gitcheck"
)

type multiPartSpec struct {
	part    string
	branch  string
	file    string
	content string
	depends []string
}

type acceptedTaskPart struct {
	part   string
	branch string
	sha    string
	wtPath string
}

func (f *mergeFixture) acceptMultiPartTask(t *testing.T, title, baseRef string, specs []multiPartSpec) (string, string, []acceptedTaskPart) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	id := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
	rows := make([]Criteria, 0, len(specs))
	for _, sp := range specs {
		rows = append(rows, Criteria{Text: title + " " + sp.part, Paths: []string{sp.file}, Depends: sp.depends})
	}
	f.post(t, Command{Action: "plan", Task: id, Rows: rows}, 200)
	current := func() card {
		for _, task := range f.Tasks {
			if task.ID == id {
				return task
			}
		}
		t.Fatalf("task %s not found in snapshot", id)
		return card{}
	}
	f.post(t, Command{Action: "approve", ID: current().Request}, 200)

	out := make([]acceptedTaskPart, 0, len(specs))
	for i, sp := range specs {
		wtPath := filepath.Join(filepath.Dir(repo.Path), "wt-"+strings.ReplaceAll(sp.branch, "/", "-"))
		f.git("worktree", "add", "-b", sp.branch, wtPath, baseRef)
		if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
			wtPath = resolved
		}
		baseSHA := runGitAt(t, wtPath, "rev-parse", "HEAD")

		start := Command{Rev: f.Rev, Action: "start", Task: id, Part: sp.part, Root: wtPath, Branch: sp.branch, SHA: baseSHA}
		run := acceptedAction(t, postFeature(f.handler, start)).Run
		f.read(t)

		sha := writeWorktreeCommit(t, wtPath, sp.file, sp.content, "feat: "+title+" "+sp.part)
		f.post(t, Command{Action: "submit", Task: id, Part: sp.part, Root: wtPath, Branch: sp.branch, Run: run, SHA: sha, Body: "verified " + sp.part}, 200)
		f.post(t, Command{Action: "approve", ID: current().Parts[i].Request}, 200)
		out = append(out, acceptedTaskPart{part: sp.part, branch: sp.branch, sha: sha, wtPath: wtPath})
	}
	c := current()
	if c.State != "merge_due" {
		t.Fatalf("expected multi-part task %s to be merge_due, got %s", title, c.State)
	}
	taskKey := fmt.Sprintf("VRN-%d", c.Number)
	return id, taskKey, out
}

func TestAtomicTaskMergeUnitGroupAndOrderParts(t *testing.T) {
	sha1 := strings.Repeat("1", 40)
	sha2 := strings.Repeat("2", 40)
	sha3 := strings.Repeat("3", 40)
	shaOther := strings.Repeat("4", 40)
	targetHead := strings.Repeat("a", 40)

	rawState, err := json.Marshal(map[string]any{
		"tasks": []map[string]any{
			{
				"number": 42,
				"repo":   "core",
				"branch": "main",
				"state":  "merge_due",
				"parts": []map[string]any{
					{"key": "R1", "state": "accepted", "commits": map[string]string{"core": sha1}, "due": []string{"core"}},
					{"key": "R2", "state": "accepted", "commits": map[string]string{"core": sha2}, "due": []string{"core"}},
					{"key": "R3", "state": "accepted", "commits": map[string]string{"core": sha3}, "due": []string{"core"}},
				},
			},
			{
				"number": 99,
				"repo":   "core",
				"branch": "main",
				"state":  "merge_due",
				"parts": []map[string]any{
					{"key": "R1", "state": "accepted", "commits": map[string]string{"core": shaOther}, "due": []string{"core"}},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Intentionally pass plans out of R1..R3 order.
	plans := []gitcheck.Integration{
		{Repo: "core", Target: "main", TargetHead: targetHead, Source: "feat/r3", SHA: sha3, Commits: []string{sha3}, Tasks: []string{"VRN-42"}, CanMerge: true},
		{Repo: "core", Target: "main", TargetHead: targetHead, Source: "feat/other", SHA: shaOther, Commits: []string{shaOther}, Tasks: []string{"VRN-99"}, CanMerge: true},
		{Repo: "core", Target: "main", TargetHead: targetHead, Source: "feat/r1", SHA: sha1, Commits: []string{sha1}, Tasks: []string{"VRN-42"}, CanMerge: true},
		{Repo: "core", Target: "main", TargetHead: targetHead, Source: "feat/r2", SHA: sha2, Commits: []string{sha2}, Tasks: []string{"VRN-42"}, CanMerge: true},
	}

	units := integration.GroupAtomicTaskMergeUnits(plans, rawState)
	if len(units) != 2 {
		t.Fatalf("expected 2 atomic task units, got %d: %+v", len(units), units)
	}
	u42 := units[0]
	if u42.TaskKey != "VRN-42" || !u42.CanMerge {
		t.Fatalf("unexpected VRN-42 unit: %+v", u42)
	}
	if !slices.Equal(u42.PartKeys, []string{"R1", "R2", "R3"}) {
		t.Fatalf("VRN-42 part keys = %v, want [R1 R2 R3]", u42.PartKeys)
	}
	if !slices.Equal(u42.Sources, []string{"feat/r1", "feat/r2", "feat/r3"}) {
		t.Fatalf("VRN-42 sources = %v, want [feat/r1 feat/r2 feat/r3]", u42.Sources)
	}

	// Missing R3 in live plans must block the whole task unit fail-closed.
	incomplete := integration.GroupAtomicTaskMergeUnits([]gitcheck.Integration{plans[2], plans[3]}, rawState)
	if len(incomplete) != 1 || incomplete[0].CanMerge || !strings.Contains(incomplete[0].MergeBlocked, "R3") {
		t.Fatalf("expected incomplete task unit to be blocked for missing R3, got %+v", incomplete)
	}
}

func TestAtomicTaskMergeUnitSingleA4Eval(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	baseMain := git("rev-parse", "main")

	taskID, taskKey, parts := f.acceptMultiPartTask(t, "atomic task three parts", baseMain, []multiPartSpec{
		{part: "R1", branch: "feat/atm-r1", file: "r1.go", content: "package p\nconst R1 = 1\n"},
		{part: "R2", branch: "feat/atm-r2", file: "r2.go", content: "package p\nconst R2 = 2\n"},
		{part: "R3", branch: "feat/atm-r3", file: "r3.go", content: "package p\nconst R3 = 3\n"},
	})

	// Advance main so all 3 part branches are diverged from main.
	git("switch", "main")
	if err := os.WriteFile(filepath.Join(f.app.repos[f.app.project].Path, "main_base.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main_base.txt")
	git("commit", "-m", "main advance")
	targetHead := git("rev-parse", "main")
	git("switch", "feat/one")
	f.read(t)

	evalLog := filepath.Join(t.TempDir(), "atomic-eval.log")
	t.Setenv("VRN_TEST_ATOMIC_EVAL_LOG", evalLog)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"test -f r1.go && test -f r2.go && test -f r3.go && test -f main_base.txt && echo eval >> \"$VRN_TEST_ATOMIC_EVAL_LOG\""}`)

	var rawState json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), f.app.stateQuery).Scan(&rawState); err != nil {
		t.Fatal(err)
	}
	svc := f.app.mergeService()
	units := svc.AtomicTaskMergeUnits(t.Context(), rawState)
	if len(units) != 1 {
		t.Fatalf("expected 1 atomic task unit, got %d: %+v", len(units), units)
	}
	if units[0].TaskKey != taskKey || !units[0].CanMerge || units[0].CombinedTreeOID == "" || len(units[0].Plans) != 3 {
		t.Fatalf("unexpected atomic unit: %+v", units[0])
	}
	if !slices.Equal(units[0].PartKeys, []string{"R1", "R2", "R3"}) {
		t.Fatalf("unit PartKeys = %v, want [R1 R2 R3]", units[0].PartKeys)
	}

	// Partial batch merge (only R1+R2 without R3) must be rejected fail-closed.
	_, partialErr := svc.MergeBatchFromMail(t.Context(), integration.MergeBatchRequest{
		Rev:        f.Rev,
		Repo:       f.app.project,
		Target:     "main",
		TargetHead: targetHead,
		Confirm:    true,
		Sources:    []string{parts[0].branch, parts[1].branch},
	})
	if partialErr == nil || !strings.Contains(partialErr.Error(), "атомарно целиком") {
		t.Fatalf("expected fail-closed atomic task error on partial merge, got %v", partialErr)
	}
	if git("rev-parse", "main") != targetHead {
		t.Fatal("partial merge rejection unexpectedly moved main")
	}
	if _, err := os.Stat(evalLog); !os.IsNotExist(err) {
		t.Fatalf("partial merge rejection must not run A4 eval, stat err=%v", err)
	}

	// Atomic task merge combines R1..R3 and runs A4 EXACTLY ONCE on the combined tree.
	resp, err := svc.MergeTaskAtomic(t.Context(), integration.AtomicTaskMergeRequest{
		CommandID:       "atomic-task-1",
		Rev:             f.Rev,
		Repo:            f.app.project,
		Target:          "main",
		TargetHead:      targetHead,
		TaskKey:         taskKey,
		Confirm:         true,
		CleanupWorktree: true,
	})
	if err != nil {
		t.Fatalf("MergeTaskAtomic failed: %v", err)
	}
	if !resp.Merged || !resp.Verified || resp.MergedCount != 3 || resp.RequestCount != 3 || resp.CombinedTree == "" {
		t.Fatalf("unexpected MergeTaskAtomic response: %+v", resp)
	}

	rawLog, err := os.ReadFile(evalLog)
	if err != nil {
		t.Fatalf("read eval log: %v", err)
	}
	if got := strings.TrimSpace(string(rawLog)); got != "eval" {
		t.Fatalf("expected exactly 1 A4 eval run for entire task R1..R3, got %q", got)
	}

	newMain := git("rev-parse", "main")
	if newMain == targetHead {
		t.Fatal("main did not advance after MergeTaskAtomic")
	}
	repo := f.app.repos[f.app.project]
	for _, p := range parts {
		if !repo.Contains(t.Context(), p.sha, newMain) {
			t.Fatalf("main %s missing merged part %s (%s)", newMain, p.part, p.sha)
		}
		if _, err := os.Stat(p.wtPath); !os.IsNotExist(err) {
			t.Fatalf("expected worktree %s to be cleaned up, stat err=%v", p.wtPath, err)
		}
	}

	f.read(t)
	for _, task := range f.Tasks {
		if task.ID == taskID && task.State != "evidence_complete" {
			t.Fatalf("task %s state = %q, want evidence_complete", taskKey, task.State)
		}
	}
}

func TestAtomicTaskMergeUnitFailClosedOnIntraTaskConflict(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	baseMain := git("rev-parse", "main")

	// Two disjoint planned paths ("collision" file vs "collision/child.txt") that collide in Git merge-tree.
	_, taskKey, _ := f.acceptMultiPartTask(t, "conflicting task parts", baseMain, []multiPartSpec{
		{part: "R1", branch: "feat/conf-r1", file: "collision", content: "file-version\n"},
		{part: "R2", branch: "feat/conf-r2", file: "collision/child.txt", content: "dir-version\n"},
	})

	git("switch", "feat/one")
	f.read(t)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)

	var rawState json.RawMessage
	if err := f.app.db.QueryRow(t.Context(), f.app.stateQuery).Scan(&rawState); err != nil {
		t.Fatal(err)
	}
	svc := f.app.mergeService()
	plans := svc.Integrations(t.Context(), rawState)
	if len(plans) != 2 {
		t.Fatalf("expected 2 live plans for conflicting task parts, got %d", len(plans))
	}
	for _, p := range plans {
		if p.CanMerge || p.BatchCompatible || !strings.Contains(p.MergeBlocked, "атомарно") {
			t.Fatalf("expected intra-task conflicting plan %s to be blocked fail-closed, got %+v", p.Source, p)
		}
	}

	units := svc.AtomicTaskMergeUnits(t.Context(), rawState)
	if len(units) != 1 || units[0].CanMerge {
		t.Fatalf("expected conflicting task unit to be non-mergeable, got %+v", units)
	}

	_, err := svc.MergeTaskAtomic(t.Context(), integration.AtomicTaskMergeRequest{
		Rev:        f.Rev,
		Repo:       f.app.project,
		Target:     "main",
		TargetHead: baseMain,
		TaskKey:    taskKey,
		Confirm:    true,
	})
	if err == nil {
		t.Fatal("expected MergeTaskAtomic to fail closed on intra-task conflict")
	}
	if git("rev-parse", "main") != baseMain {
		t.Fatal("main was mutated despite intra-task conflict")
	}
}

func TestAtomicTaskMergeUnitFailClosedOnA4Failure(t *testing.T) {
	f := newMergeFixture(t)
	git := f.git
	baseMain := git("rev-parse", "main")

	taskID, taskKey, _ := f.acceptMultiPartTask(t, "failing a4 task", baseMain, []multiPartSpec{
		{part: "R1", branch: "feat/fail-r1", file: "f1.go", content: "package p\nconst F1 = 1\n"},
		{part: "R2", branch: "feat/fail-r2", file: "f2.go", content: "package p\nconst F2 = 2\n"},
	})

	git("switch", "feat/one")
	f.read(t)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"exit 1"}`)

	_, err := f.app.mergeService().MergeTaskAtomic(t.Context(), integration.AtomicTaskMergeRequest{
		Rev:        f.Rev,
		Repo:       f.app.project,
		Target:     "main",
		TargetHead: baseMain,
		TaskKey:    taskKey,
		Confirm:    true,
	})
	if err == nil {
		t.Fatal("expected MergeTaskAtomic to fail when A4 check fails")
	}
	if git("rev-parse", "main") != baseMain {
		t.Fatal("main moved despite A4 failure")
	}
	f.read(t)
	for _, task := range f.Tasks {
		if task.ID == taskID && task.State != "merge_due" {
			t.Fatalf("task %s state = %q, want merge_due after failed A4", taskKey, task.State)
		}
	}
}
