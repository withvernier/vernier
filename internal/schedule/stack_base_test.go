package schedule

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func commitTestFile(t *testing.T, repo, rel, content string) string {
	t.Helper()
	full := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", rel)
	gitRun(t, repo, "commit", "-m", "edit "+rel)
	return gitRun(t, repo, "rev-parse", "HEAD")
}

func TestStackBaseLinearStackAndTransitiveDeps(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/r1", mainHead)
	shaA := commitTestFile(t, repo, "docs/plan.md", "plan\n")

	gitRun(t, repo, "checkout", "-b", "feat/r2", shaA)
	shaB := commitTestFile(t, repo, "tests/a.go", "package tests\n")

	gitRun(t, repo, "checkout", "-b", "feat/r4", shaB)
	shaC := commitTestFile(t, repo, "pkg/extra.go", "package pkg\n")
	gitRun(t, repo, "checkout", "main")

	task := Task{
		ID: "t1", Number: 10, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"docs/"}, Commits: map[string]string{"repo": shaA}, Due: []string{"repo"}},
			{Key: "R2", State: "accepted", Paths: []string{"tests/"}, Depends: []string{"R1"}, Commits: map[string]string{"repo": shaB}, Due: []string{"repo"}},
			{Key: "R3", State: "missing", Paths: []string{"tests/"}, Depends: []string{"R1"}},
			{Key: "R4", State: "accepted", Paths: []string{"pkg/"}, Depends: []string{"R2"}, Commits: map[string]string{"repo": shaC}, Due: []string{"repo"}},
			{Key: "R5", State: "missing", Paths: []string{"other.go"}, Depends: []string{"R2"}},
		},
		History: []Review{
			{ID: 1, Key: "R1", Commits: map[string]string{"repo": shaA}, Checkout: &Checkout{Branch: "feat/r1", Base: mainHead}},
			{ID: 2, Key: "R2", Commits: map[string]string{"repo": shaB}, Checkout: &Checkout{Branch: "feat/r2", Base: shaA}},
			{ID: 3, Key: "R4", Commits: map[string]string{"repo": shaC}, Checkout: &Checkout{Branch: "feat/r4", Base: shaB}},
		},
	}
	// Pass Snapshot with Tasks == nil to verify StackBaseForPart includes task t in acceptedMap.
	snap := Snapshot{Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}}

	// R3 requires {R1, R2}; R2 is itself in required so it must be preferred over R4 (not in required).
	sb3 := StackBaseForPart(t.Context(), snap, task, task.Parts[2])
	if sb3 == nil || sb3.Part != "R2" || sb3.SHA != shaB {
		t.Fatalf("R3 stack base = %+v, want R2 (%s)", sb3, shaB)
	}

	// R5 depends on R2 (transitively on R1); R2 covers {R1, R2} and is in required -> R2 wins over R4.
	sb5 := StackBaseForPart(t.Context(), snap, task, task.Parts[4])
	if sb5 == nil || sb5.Part != "R2" || sb5.SHA != shaB {
		t.Fatalf("R5 stack base = %+v, want R2 (%s)", sb5, shaB)
	}
}

func TestStackBaseCommonDescendantOverDivergingSiblings(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/r1", mainHead)
	shaA := commitTestFile(t, repo, "docs/plan.md", "plan\n")

	gitRun(t, repo, "checkout", "-b", "feat/r2", mainHead)
	shaB := commitTestFile(t, repo, "tests/a.go", "package tests\n")

	// R4 merges both R1 and R2 into a common accepted descendant.
	gitRun(t, repo, "checkout", "-b", "feat/r4", shaA)
	gitRun(t, repo, "merge", "--no-ff", "-m", "merge r2", shaB)
	shaM := gitRun(t, repo, "rev-parse", "HEAD")
	gitRun(t, repo, "checkout", "main")

	task := Task{
		ID: "t2", Number: 20, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"docs/"}, Commits: map[string]string{"repo": shaA}, Due: []string{"repo"}},
			{Key: "R2", State: "accepted", Paths: []string{"tests/"}, Commits: map[string]string{"repo": shaB}, Due: []string{"repo"}},
			{Key: "R3", State: "missing", Paths: []string{"tests/"}, Depends: []string{"R1"}},
			{Key: "R4", State: "accepted", Paths: []string{"pkg/"}, Commits: map[string]string{"repo": shaM}, Due: []string{"repo"}},
		},
		History: []Review{
			{ID: 1, Key: "R1", Commits: map[string]string{"repo": shaA}, Checkout: &Checkout{Branch: "feat/r1", Base: mainHead}},
			{ID: 2, Key: "R2", Commits: map[string]string{"repo": shaB}, Checkout: &Checkout{Branch: "feat/r2", Base: mainHead}},
			{ID: 3, Key: "R4", Commits: map[string]string{"repo": shaM}, Checkout: &Checkout{Branch: "feat/r4", Base: mainHead}},
		},
	}
	snap := Snapshot{
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{task},
	}

	sb := StackBaseForPart(t.Context(), snap, task, task.Parts[2])
	if sb == nil || sb.Part != "R4" || sb.SHA != shaM {
		t.Fatalf("expected common descendant R4 (%s), got %+v", shaM, sb)
	}
}

func TestStackBaseActualDiffVsDeclaredAndSharedReviewSHA(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/r1", mainHead)
	shaA := commitTestFile(t, repo, "docs/plan.md", "plan\n")

	// R2 declared tests/ but actually only modified docs/extra.md on a diverging branch.
	gitRun(t, repo, "checkout", "-b", "feat/r2", mainHead)
	shaB := commitTestFile(t, repo, "docs/extra.md", "extra\n")
	gitRun(t, repo, "checkout", "main")

	task := Task{
		ID: "t3", Number: 30, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"docs/"}, Commits: map[string]string{"repo": shaA}, Due: []string{"repo"}},
			{Key: "R2", State: "accepted", Paths: []string{"tests/"}, Commits: map[string]string{"repo": shaB}, Due: []string{"repo"}},
			{Key: "R3", State: "missing", Paths: []string{"tests/"}, Depends: []string{"R1"}},
		},
		History: []Review{
			{ID: 1, Key: "R1", Commits: map[string]string{"repo": shaA}, Checkout: &Checkout{Branch: "feat/r1", Base: mainHead}},
			{ID: 2, Key: "R2", Commits: map[string]string{"repo": shaB}, Checkout: &Checkout{Branch: "feat/r2", Base: mainHead}},
		},
	}
	snap := Snapshot{
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{task},
	}

	// Actual diff of R2 does not touch tests/ -> R2 is not required -> R1 is valid stack base.
	sb := StackBaseForPart(t.Context(), snap, task, task.Parts[2])
	if sb == nil || sb.Part != "R1" || sb.SHA != shaA {
		t.Fatalf("expected R1 (%s) when R2 actual diff does not overlap tests/, got %+v", shaA, sb)
	}

	// If another approved task holds a review on shaA, shaA must be treated as unaccepted -> nil.
	otherReviewTask := Task{
		ID: "t4", Number: 31, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "review", Paths: []string{"docs/"}, Commits: map[string]string{"repo": shaA}, Due: []string{"repo"}},
		},
	}
	snapWithReview := Snapshot{
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{task, otherReviewTask},
	}
	if sb2 := StackBaseForPart(t.Context(), snapWithReview, task, task.Parts[2]); sb2 != nil {
		t.Fatalf("expected nil stack base when shaA also has review state, got %+v", sb2)
	}
}

func TestOfflineStackBaseAndPendingBlockerFallback(t *testing.T) {
	t.Parallel()

	task := Task{
		Number: 40, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"docs/"}, Commits: map[string]string{"repo": "1111111aaaa"}, Due: []string{"repo"}},
			{Key: "R2", State: "accepted", Paths: []string{"tests/"}, Commits: map[string]string{"repo": "2222222bbbb"}, Due: []string{"repo"}},
			{Key: "R3", State: "missing", Paths: []string{"tests/"}, Depends: []string{"R1"}},
		},
	}
	snap := Snapshot{Tasks: []Task{task}} // repoPath == "" -> offline fallback

	sb := StackBaseForPart(t.Context(), snap, task, task.Parts[2])
	if sb == nil || sb.Part != "R1" || sb.SHA != "1111111aaaa" {
		t.Fatalf("offline StackBaseForPart = %+v, want R1", sb)
	}

	idx := NewPendingIndex([]Task{task})
	// Offline with matching stackBase SHA for single overlapping part -> allowed.
	taskSingle := Task{
		Number: 41, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"tests/"}, Commits: map[string]string{"repo": "1111111aaaa"}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"tests/"}, Depends: []string{"R1"}},
		},
	}
	idxSingle := NewPendingIndex([]Task{taskSingle})
	if r := idxSingle.BlockerWithStackBase(t.Context(), snap, taskSingle, taskSingle.Parts[1], &StackBase{Part: "R1", SHA: "1111111aaaa"}, nil); r != nil {
		t.Fatalf("expected nil blocker when offline stackBase matches o.SHA, got %+v", r)
	}
	// Offline when R2 overlaps but stackBase points to R1 -> git_unverified.
	if r := idx.BlockerWithStackBase(t.Context(), snap, task, task.Parts[2], sb, nil); r == nil || r.Code != "git_unverified" {
		t.Fatalf("expected git_unverified for uncovered offline sibling, got %+v", r)
	}
}

func TestStackBaseRejectsDivergenceConflictWithTarget(t *testing.T) {
	repo := initTestRepo(t)
	commitTestFile(t, repo, "shared.txt", "base\n")
	baseHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/r1", baseHead)
	shaR1 := commitTestFile(t, repo, "shared.txt", "from r1\n")

	gitRun(t, repo, "checkout", "main")
	commitTestFile(t, repo, "shared.txt", "from main\n")

	task := Task{
		ID: "t-conflict", Number: 50, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"shared.txt"}, Commits: map[string]string{"repo": shaR1}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"other.txt"}},
			{Key: "R3", State: "missing", Paths: []string{"shared.txt"}, Depends: []string{"R1"}},
		},
		History: []Review{
			{ID: 1, Key: "R1", Commits: map[string]string{"repo": shaR1}, Checkout: &Checkout{Branch: "feat/r1", Base: baseHead}},
		},
	}
	snap := Snapshot{Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{task}}

	// Unrelated R2 must NOT stack on conflicting R1 via selectLowerOrderCandidate.
	if sb2 := StackBaseForPart(t.Context(), snap, task, task.Parts[1]); sb2 != nil {
		t.Fatalf("expected nil stack base for unrelated R2 when R1 conflicts with main, got %+v", sb2)
	}
	// Dependent/overlapping R3 must NOT select conflicting R1 and must be blocked before dispatch.
	if sb3 := StackBaseForPart(t.Context(), snap, task, task.Parts[2]); sb3 != nil {
		t.Fatalf("expected nil stack base for dependent R3 when R1 conflicts with main, got %+v", sb3)
	}
	adm, err := Assess(t.Context(), snap, "", Options{})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(adm.Eligible) != 1 || adm.Eligible[0].Part != "R2" || adm.Eligible[0].StackBase != nil {
		t.Fatalf("expected only R2 eligible with nil StackBase, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
	if len(adm.Waiting) != 1 || adm.Waiting[0].Part != "R3" || adm.Waiting[0].Reasons[0].Code != "pending_result" {
		t.Fatalf("expected R3 blocked before dispatch with pending_result, got waiting=%+v", adm.Waiting)
	}
	// Even with an explicit stale StackBase pointing to conflicting R1, BlockerWithStackBase must reject it.
	idx := NewPendingIndex([]Task{task})
	if reason := idx.BlockerWithStackBase(t.Context(), snap, task, task.Parts[2], &StackBase{Part: "R1", SHA: shaR1}, nil); reason == nil || reason.Code != "pending_result" {
		t.Fatalf("expected pending_result when stackBase conflicts with main, got %+v", reason)
	}
}

func TestStackBasePrefersImmutableSHAWhenBranchMoved(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/r1", mainHead)
	shaR1 := commitTestFile(t, repo, "docs/a.md", "accepted\n")
	// Move branch feat/r1 ahead to an unaccepted commit.
	commitTestFile(t, repo, "docs/extra.md", "unaccepted\n")
	gitRun(t, repo, "checkout", "main")

	task := Task{
		ID: "t-moved", Number: 51, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"docs/"}, Commits: map[string]string{"repo": shaR1}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"docs/"}, Depends: []string{"R1"}},
		},
		History: []Review{
			{ID: 1, Key: "R1", Commits: map[string]string{"repo": shaR1}, Checkout: &Checkout{Branch: "feat/r1", Base: mainHead}},
		},
	}
	snap := Snapshot{Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{task}}

	sb := StackBaseForPart(t.Context(), snap, task, task.Parts[1])
	if sb == nil || sb.SHA != shaR1 {
		t.Fatalf("expected stack base SHA %s, got %+v", shaR1, sb)
	}
	if sb.Branch != "" || strings.Contains(sb.Command, "feat/r1") || !strings.Contains(sb.Command, shaR1) {
		t.Fatalf("expected moved branch to be ignored in favor of immutable SHA: %+v", sb)
	}
}

func TestPendingCrossTaskCoverageCheckoutOrderAndEmptyDiff(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/cross", mainHead)
	shaCross := commitTestFile(t, repo, "pkg/shared.go", "package pkg\n")
	gitRun(t, repo, "checkout", "-b", "feat/t2-r1", shaCross)
	shaT2R1 := commitTestFile(t, repo, "pkg/t2.go", "package pkg\n")

	gitRun(t, repo, "checkout", "-b", "feat/empty", mainHead)
	gitRun(t, repo, "commit", "--allow-empty", "-m", "empty accepted")
	shaEmpty := gitRun(t, repo, "rev-parse", "HEAD")
	gitRun(t, repo, "checkout", "main")

	t1 := Task{
		ID: "t1", Number: 60, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/shared.go"}, Commits: map[string]string{"repo": shaCross}, Due: []string{"repo"}},
		},
		History: []Review{
			// DESC order: newest review first.
			{ID: 30, Key: "R1", Commits: map[string]string{"repo": shaCross}, Checkout: &Checkout{Branch: "feat/newest", Base: mainHead}},
			{ID: 20, Key: "R1", Commits: map[string]string{"repo": shaCross}, Checkout: &Checkout{Branch: "feat/req20", Base: mainHead}},
			{ID: 10, Key: "R1", Commits: map[string]string{"repo": shaCross}, Checkout: &Checkout{Branch: "feat/oldest", Base: mainHead}},
		},
	}
	// Request match takes priority over DESC order; without Request, highest r.ID wins.
	if br, _ := PartReviewCheckout(t1, PartSpec{Key: "R1", Request: 20}, shaCross); br != "feat/req20" {
		t.Fatalf("PartReviewCheckout by Request = %q, want feat/req20", br)
	}
	if br, _ := PartReviewCheckout(t1, PartSpec{Key: "R1"}, shaCross); br != "feat/newest" {
		t.Fatalf("PartReviewCheckout by max ID = %q, want feat/newest", br)
	}

	t2 := Task{
		ID: "t2", Number: 61, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/t2.go"}, Commits: map[string]string{"repo": shaT2R1}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"pkg/shared.go"}},
		},
	}
	snap := Snapshot{Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{t1, t2}}
	idx := NewPendingIndex(snap.Tasks)
	// Cross-task accepted t1:R1 (shaCross) is covered by stackBase shaT2R1 -> no blocker.
	if reason := idx.BlockerWithStackBase(t.Context(), snap, t2, t2.Parts[1], &StackBase{Part: "R1", SHA: shaT2R1}, nil); reason != nil {
		t.Fatalf("expected cross-task accepted commit covered by stackBase to unblock, got %+v", reason)
	}

	// Empty commit diff must fail-closed to declared paths.
	tEmpty := Task{
		ID: "t3", Number: 62, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/only.go"}, Commits: map[string]string{"repo": shaEmpty}, Due: []string{"repo"}},
		},
		History: []Review{
			{ID: 1, Key: "R1", Commits: map[string]string{"repo": shaEmpty}, Checkout: &Checkout{Branch: "feat/empty", Base: mainHead}},
		},
	}
	idxEmpty := NewPendingIndex([]Task{tEmpty})
	if reason := idxEmpty.Blocker(t.Context(), snap, Task{Number: 63, Repo: "repo", Branch: "main"}, PartSpec{Key: "R1", Paths: []string{"pkg/only.go"}}, nil); reason == nil || reason.Code != "pending_result" {
		t.Fatalf("expected empty diff to fail-closed to declared paths, got %+v", reason)
	}
}

func TestDerivedPathsRespectActiveBranchAndTaskBranch(t *testing.T) {
	repo := initTestRepo(t)
	commitTestFile(t, repo, derivedPolicyPath, "derived_paths:\n  - paths: [gen/main/]\n    regen: buf generate\n")
	gitRun(t, repo, "checkout", "-b", "feat/v2")
	commitTestFile(t, repo, derivedPolicyPath, "derived_paths:\n  - paths: [gen/v2/]\n    regen: buf generate\n")
	gitRun(t, repo, "checkout", "main")

	snap := Snapshot{
		ActiveBranch: "feat/v2",
		Repos:        map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{
			{ID: "t1", Number: 70, Repo: "repo", Branch: "feat/v2", State: "results_due", Verdict: "approve"},
		},
	}
	snap.LoadRepoDerivedPaths(t.Context())

	v2Paths := snap.DerivedPathsFor("repo", "feat/v2")
	if !slices.Equal(v2Paths, []string{"gen/v2/"}) {
		t.Fatalf("DerivedPathsFor(feat/v2) = %v, want [gen/v2/]", v2Paths)
	}
	if mainPaths := snap.DerivedPathsFor("repo", "main"); len(mainPaths) != 0 {
		t.Fatalf("main policy must not leak when ActiveBranch=feat/v2, got %v", mainPaths)
	}
}
