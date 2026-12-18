package agentcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func pendingFixture(t *testing.T) (state, string, func(...string)) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "project")
	repo, err := gitcheck.Demo(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	// Make export-csv actually touch docs/a.md so accepted actual-diff overlap matches docs/a.md.
	run("switch", "export-csv")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "a.md"), []byte("# Doc A\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "docs/a.md")
	run("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--amend", "--no-edit")
	run("switch", "main")
	sha, err := repo.Head(t.Context(), "export-csv")
	if err != nil {
		t.Fatal(err)
	}
	var s state
	s.Project = repo.Key
	s.Repos = map[string]struct{ Path, Branch string }{repo.Key: {root, "main"}}
	makeTask := func(number int64, path string) task {
		return task{Number: number, Kind: "work", Repo: repo.Key, Branch: "main", Plan: 1, Verdict: "approve", State: "results_due", Parts: []part{{Key: "R1", State: "missing", Paths: []string{path}}}}
	}
	owner := makeTask(216, "docs/")
	owner.State = "merge_due"
	p := &owner.Parts[0]
	p.State = "accepted"
	p.Due = []string{repo.Key}
	p.Commits = map[string]string{repo.Key: sha}
	s.Data.Tasks = []task{owner, makeTask(197, "docs/a.md"), makeTask(220, "web/input.ts")}
	return s, sha, run
}

func TestSchedulePendingPaths(t *testing.T) {
	s, sha, _ := pendingFixture(t)
	for _, status := range []string{"accepted", "review"} {
		s.Data.Tasks[0].Parts[0].State = status
		report := buildSchedule(s, "")
		if len(report.Compatible) != 1 || report.Compatible[0].Task != "VRN-220" || len(report.Waiting) != 1 || report.Waiting[0].Task != "VRN-197" {
			t.Fatalf("bad schedule: %+v", report)
		}
		r := report.Waiting[0].Reasons[0]
		if r.Code != "pending_result" || r.Owner == nil || r.Owner.Task != "VRN-216" || r.Owner.Part != "R1" || r.Next == "" || r.Status != status || !strings.Contains(r.Message, sha[:7]) || len(r.Paths) != 1 || r.Paths[0] != "docs/a.md" {
			t.Fatalf("incomplete reason: %+v", r)
		}
	}
	s.Data.Tasks[0].Branch = "other"
	if r := buildSchedule(s, ""); len(r.Waiting) != 0 {
		t.Fatalf("unrelated target: %+v", r)
	}
}

func TestSchedulePendingBase(t *testing.T) {
	s, sha, git := pendingFixture(t)
	git("switch", "export-csv")
	if r := buildSchedule(s, ""); len(r.Compatible) != 2 {
		t.Fatalf("accepted parent: %+v", r)
	}
	p := &s.Data.Tasks[0].Parts[0]
	p.State = "review"
	if r := buildSchedule(s, ""); len(r.Waiting) != 1 || !strings.Contains(r.Waiting[0].Reason, sha[:7]) {
		t.Fatalf("unapproved parent: %+v", r)
	}
	p.State = "accepted"
	git("switch", "main")
	git("merge", "--ff-only", "export-csv")
	if r := buildSchedule(s, ""); len(r.Compatible) != 2 {
		t.Fatalf("already included: %+v", r)
	}
}

func TestSchedulePendingUnverified(t *testing.T) {
	s, _, _ := pendingFixture(t)
	s.Data.Tasks[0].Parts[0].Commits[s.Project] = strings.Repeat("a", 40)
	if r := buildSchedule(s, ""); len(r.Waiting) != 1 || r.Waiting[0].Reasons[0].Code != "git_unverified" {
		t.Fatalf("missing object: %+v", r)
	}
}

func TestSchedulePendingDuplicateReview(t *testing.T) {
	s, sha, git := pendingFixture(t)
	git("switch", "export-csv")
	duplicate := s.Data.Tasks[0]
	duplicate.Number = 230
	duplicate.Parts = []part{{Key: "R1", State: "review", Due: []string{s.Project}, Commits: map[string]string{s.Project: sha}, Paths: []string{"other/"}}}
	s.Data.Tasks = append(s.Data.Tasks, duplicate)
	r := buildSchedule(s, "")
	if len(r.Waiting) != 1 || !strings.Contains(r.Waiting[0].Reason, sha[:7]) {
		t.Fatalf("second review ignored: %+v", r)
	}
}

func TestSchedulePendingUnblocksNextChoice(t *testing.T) {
	s, _, _ := pendingFixture(t)
	s.Data.Tasks[1].Parts[0].Paths = append(s.Data.Tasks[1].Parts[0].Paths, "web/")
	r := buildSchedule(s, "")
	if len(r.Compatible) != 1 || r.Compatible[0].Task != "VRN-220" || len(r.Waiting) != 1 {
		t.Fatalf("blocked candidate occupied paths: %+v", r)
	}
}

func TestScheduleAcceptedUsesActualDiffAndReviewUsesFullScope(t *testing.T) {
	s, _, git := pendingFixture(t)
	root := s.Repos[s.Project].Path
	// Create a branch whose commit only touches docs/b.md even though its declared plan path is docs/.
	git("switch", "-c", "feat/docs-b", "main")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "b.md"), []byte("# Doc B\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "docs/b.md")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "docs: add b.md")
	repo := gitcheck.Repository{Key: s.Project, Path: root, Branch: "main"}
	shaB, err := repo.Head(t.Context(), "feat/docs-b")
	if err != nil {
		t.Fatal(err)
	}
	git("switch", "main")

	s.Data.Tasks[0].Parts[0].Commits[s.Project] = shaB
	s.Data.Tasks[0].Parts[0].State = "accepted"
	// Accepted commit only changed docs/b.md -> VRN-197 (docs/a.md) MUST NOT be blocked!
	rAcc := buildSchedule(s, "")
	if len(rAcc.Waiting) != 0 || len(rAcc.Compatible) != 2 {
		t.Fatalf("accepted narrow diff should not block docs/a.md: %+v", rAcc)
	}

	// In review state, MUST guard full declared scope docs/ -> VRN-197 IS blocked with wait_review!
	s.Data.Tasks[0].Parts[0].State = "review"
	rRev := buildSchedule(s, "")
	if len(rRev.Waiting) != 1 || rRev.Waiting[0].Task != "VRN-197" {
		t.Fatalf("review part must still block full declared scope docs/: %+v", rRev)
	}
	if rRev.Waiting[0].Unblock == nil || rRev.Waiting[0].Unblock.Action != "wait_review" {
		t.Fatalf("expected wait_review structured unblock hint, got %+v", rRev.Waiting[0].Unblock)
	}
}

func TestScheduleStackBaseForR2AfterAcceptedR1(t *testing.T) {
	s, sha, _ := pendingFixture(t)
	s.Data.Rev = 900
	owner := &s.Data.Tasks[0]
	owner.State = "results_due"
	owner.Parts[0].Request = 41
	owner.History = []review{{
		ID:       41,
		Plan:     1,
		Key:      "R1",
		Decision: "approve",
		Commits:  map[string]string{s.Project: sha},
		Checkout: &struct {
			Run    int64  `json:"run"`
			Branch string `json:"branch"`
			Base   string `json:"base"`
			Holder string `json:"holder,omitempty"`
		}{Run: 7, Branch: "export-csv"},
	}}
	// R2 of the SAME task overlaps docs/a.md AND depends on accepted R1.
	owner.Parts = append(owner.Parts, part{
		Key:     "R2",
		State:   "missing",
		Paths:   []string{"docs/a.md"},
		Depends: []string{"R1"},
	})
	// Keep only owner and unrelated VRN-220 so VRN-197 doesn't interfere.
	s.Data.Tasks = []task{*owner, s.Data.Tasks[2]}

	r := buildSchedule(s, "")
	var r2 *schedulePart
	for i := range r.Compatible {
		if r.Compatible[i].Task == "VRN-216" && r.Compatible[i].Part == "R2" {
			r2 = &r.Compatible[i]
		}
	}
	if r2 == nil {
		t.Fatalf("R2 should NOT be blocked by its own accepted R1; got compatible=%+v waiting=%+v", r.Compatible, r.Waiting)
	}
	if r2.StackBase == nil || r2.StackBase.Part != "R1" || r2.StackBase.Branch != "export-csv" || r2.StackBase.SHA != sha {
		t.Fatalf("unexpected stack_base for R2: %+v", r2.StackBase)
	}
	if !strings.Contains(r2.StackBase.Command, "git worktree add") || !strings.Contains(r2.StackBase.Command, "export-csv") {
		t.Fatalf("expected stacked worktree command in stack_base: %+v", r2.StackBase)
	}
}

func TestSchedulePlanPathDriftBlocksWithReplanHint(t *testing.T) {
	s, _, git := pendingFixture(t)
	root := s.Repos[s.Project].Path
	s.Data.Rev = 777

	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "old.go"), []byte("package pkg\n\nfunc Hello() string { return \"ok\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "pkg/old.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "feat: add pkg/old.go")
	git("mv", "pkg/old.go", "pkg/new.go")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "refactor: rename old.go to new.go")

	driftedTask := task{
		Number: 300, Title: "P1 · Stale plan", Kind: "work", Repo: s.Project, Branch: "main",
		Plan: 1, Verdict: "approve", State: "results_due",
		Parts: []part{{Key: "R1", State: "missing", Paths: []string{"pkg/old.go"}}},
	}
	newFileTask := task{
		Number: 301, Title: "P1 · New file plan", Kind: "work", Repo: s.Project, Branch: "main",
		Plan: 1, Verdict: "approve", State: "results_due",
		Parts: []part{{Key: "R1", State: "missing", Paths: []string{"pkg/brand_new.go"}}},
	}
	s.Data.Tasks = []task{driftedTask, newFileTask}

	r := buildSchedule(s, "")
	if len(r.Compatible) != 1 || r.Compatible[0].Task != "VRN-301" {
		t.Fatalf("expected only new-file task compatible, got %+v", r.Compatible)
	}
	if len(r.Waiting) != 1 || r.Waiting[0].Task != "VRN-300" {
		t.Fatalf("expected stale-path task waiting, got %+v", r.Waiting)
	}
	w := r.Waiting[0]
	if len(w.Reasons) != 1 || w.Reasons[0].Code != "plan_path_drift" {
		t.Fatalf("expected plan_path_drift reason, got %+v", w.Reasons)
	}
	if !strings.Contains(w.UnblockHint, "pkg/old.go -> pkg/new.go") || !strings.Contains(w.UnblockHint, "vrn agent plan VRN-300 -rev 777 -impact R1") {
		t.Fatalf("unexpected unblock_hint for plan_path_drift: %q", w.UnblockHint)
	}
	if w.Unblock == nil || w.Unblock.Action != "replan_path_drift" || !strings.Contains(w.Unblock.Command, "vrn agent plan VRN-300") {
		t.Fatalf("unexpected structured unblock for plan_path_drift: %+v", w.Unblock)
	}
	// Fail-closed: AllowedPaths must never be auto-expanded to pkg/new.go.
	if !slices.Equal(w.Paths, []string{"pkg/old.go"}) {
		t.Fatalf("planned paths must not be mutated/expanded, got %v", w.Paths)
	}
}
