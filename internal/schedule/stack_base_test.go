package schedule

import (
	"os"
	"path/filepath"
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
