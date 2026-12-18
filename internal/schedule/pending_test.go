package schedule

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestNewPendingIndexAndPartReviewCheckout(t *testing.T) {
	t.Parallel()

	tasks := []Task{
		{Number: 1, Repo: "", Branch: "main", Verdict: "approve", Parts: []PartSpec{{Key: "R1", State: "review", Commits: map[string]string{"r": "aaa"}, Due: []string{"r"}}}},
		{Number: 2, Repo: "r", Branch: "main", Verdict: "reject", Parts: []PartSpec{{Key: "R1", State: "review", Commits: map[string]string{"r": "bbb"}, Due: []string{"r"}}}},
		{
			Number: 3, Repo: "r", Branch: "main", Verdict: "approve",
			Parts: []PartSpec{
				{Key: "R1", State: "missing", Commits: map[string]string{"r": "ccc"}, Due: []string{"r"}},
				{Key: "R2", State: "accepted", Request: 20, Commits: map[string]string{"r": "sha1111"}, Due: []string{"r"}, Paths: []string{"a.go"}},
				{Key: "R3", State: "review", Commits: map[string]string{"r": "sha1111"}, Due: []string{"r"}, Paths: []string{"b.go"}},
				{Key: "R4", State: "accepted", Commits: map[string]string{"r": "sha2222"}, Due: []string{"other"}},
			},
			History: []Review{
				{ID: 10, Key: "R2", Commits: map[string]string{"r": "sha1111"}, Checkout: &Checkout{Branch: " feat/old ", Base: " main "}},
				{ID: 20, Key: "R2", Checkout: &Checkout{Branch: " feat/req20 ", Base: " base20 "}},
				{ID: 21, Key: "R3", Commits: map[string]string{"r": "sha1111"}, Checkout: nil},
				{ID: 22, Key: "R3", Commits: map[string]string{"r": "sha1111"}, Checkout: &Checkout{Branch: " feat/r3 ", Base: " base3 "}},
			},
		},
	}

	idx := NewPendingIndex(tasks)
	g := idx[pendingTarget{"r", "main"}]
	if g == nil || len(g.results) != 2 {
		t.Fatalf("expected 2 indexed pending results, got %+v", g)
	}
	// R2 accepted then R3 review with same SHA -> review must mark g.accepted[sha] = false.
	if g.accepted["sha1111"] {
		t.Fatalf("expected review state to override accepted flag for sha1111")
	}
	if g.results[0].branch != "feat/req20" || g.results[0].base != "base20" {
		t.Fatalf("expected checkout matched by request ID, got %+v", g.results[0])
	}
	if g.results[1].branch != "feat/r3" || g.results[1].base != "base3" {
		t.Fatalf("expected checkout matched by sha, got %+v", g.results[1])
	}
	if b, base := PartReviewCheckout(tasks[2], PartSpec{Key: "R9"}, "missing"); b != "" || base != "" {
		t.Fatalf("expected empty checkout for unknown part, got %q %q", b, base)
	}
}

func TestPendingBlockerWithGitRepo(t *testing.T) {
	repo := initTestRepo(t)
	baseSHA := gitRun(t, repo, "rev-parse", "HEAD")

	// Branch 1: unmerged review modifying keep.go
	gitRun(t, repo, "checkout", "-b", "feat/review")
	if err := os.WriteFile(filepath.Join(repo, "keep.go"), []byte("package keep\n// review\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "keep.go")
	gitRun(t, repo, "commit", "-m", "review edit")
	reviewSHA := gitRun(t, repo, "rev-parse", "HEAD")

	// Branch 2: unmerged accepted commit touching only extra.go (even though declared paths include keep.go)
	gitRun(t, repo, "checkout", "main")
	gitRun(t, repo, "checkout", "-b", "feat/accepted")
	if err := os.WriteFile(filepath.Join(repo, "extra.go"), []byte("package extra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "extra.go")
	gitRun(t, repo, "commit", "-m", "accepted edit")
	acceptedSHA := gitRun(t, repo, "rev-parse", "HEAD")

	// Branch 3: merged commit on main
	gitRun(t, repo, "checkout", "main")
	if err := os.WriteFile(filepath.Join(repo, "merged.go"), []byte("package merged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "merged.go")
	gitRun(t, repo, "commit", "-m", "merged edit")
	mergedSHA := gitRun(t, repo, "rev-parse", "HEAD")

	snap := Snapshot{
		Rev:   12,
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
	}

	pendingTasks := []Task{
		{
			Number: 1, Repo: "repo", Branch: "main", Verdict: "approve",
			Parts: []PartSpec{
				{Key: "R1", State: "review", Paths: []string{"keep.go"}, Commits: map[string]string{"repo": reviewSHA}, Due: []string{"repo"}},
				{Key: "R2", State: "accepted", Paths: []string{"keep.go", "extra.go"}, Commits: map[string]string{"repo": acceptedSHA}, Due: []string{"repo"}},
				{Key: "R3", State: "review", Paths: []string{"merged.go"}, Commits: map[string]string{"repo": mergedSHA}, Due: []string{"repo"}},
			},
			History: []Review{
				{ID: 1, Key: "R2", Commits: map[string]string{"repo": acceptedSHA}, Checkout: &Checkout{Branch: "feat/accepted", Base: baseSHA}},
			},
		},
	}

	idx := NewPendingIndex(pendingTasks)
	candidateTask := Task{Number: 2, Repo: "repo", Branch: "main"}

	// Review overlap -> wait_review
	if r := idx.Blocker(t.Context(), snap, candidateTask, PartSpec{Key: "R1", Paths: []string{"keep.go"}}, nil); r == nil || r.Code != "pending_result" || r.Next != "wait_review" {
		t.Fatalf("expected pending_result/wait_review, got %+v", r)
	}
	// Repeat to hit probe cache
	if r := idx.Blocker(t.Context(), snap, candidateTask, PartSpec{Key: "R1", Paths: []string{"keep.go"}}, nil); r == nil || r.Next != "wait_review" {
		t.Fatalf("expected cached pending_result/wait_review, got %+v", r)
	}
	// Accepted overlap on extra.go (actually modified in diff) -> wait_merge
	if r := idx.Blocker(t.Context(), snap, candidateTask, PartSpec{Key: "R2", Paths: []string{"extra.go"}}, nil); r == nil || r.Code != "pending_result" || r.Next != "wait_merge" {
		t.Fatalf("expected pending_result/wait_merge, got %+v", r)
	}
	// Repeat accepted check to hit diffCache
	if r := idx.Blocker(t.Context(), snap, candidateTask, PartSpec{Key: "R2", Paths: []string{"extra.go"}}, nil); r == nil || r.Next != "wait_merge" {
		t.Fatalf("expected cached diff pending_result/wait_merge, got %+v", r)
	}
	// Merged review commit -> already in main, no blocker
	if r := idx.Blocker(t.Context(), snap, candidateTask, PartSpec{Key: "R3", Paths: []string{"merged.go"}}, nil); r != nil {
		t.Fatalf("expected nil blocker for merged commit, got %+v", r)
	}
	// Same task + same part ignored; same task + accepted sibling ignored; empty paths ignored
	if r := idx.Blocker(t.Context(), snap, pendingTasks[0], PartSpec{Key: "R1", Paths: []string{"keep.go"}}, nil); r != nil {
		t.Fatalf("expected self + accepted sibling to be ignored, got %+v", r)
	}
	if r := idx.Blocker(t.Context(), snap, candidateTask, PartSpec{Key: "R4", Paths: nil}, nil); r != nil {
		t.Fatalf("expected nil blocker for empty paths, got %+v", r)
	}
}

func TestPendingBlockerErrorsAndEffectivePathsFallback(t *testing.T) {
	t.Parallel()

	t1 := Task{
		Number: 1, Repo: "repo", Branch: "main", Verdict: "approve",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"a.go"}, Commits: map[string]string{"repo": "deadbeef"}, Due: []string{"repo"}},
		},
	}
	t2 := Task{Number: 2, Repo: "repo", Branch: "main"}

	// Empty repo path -> effectivePaths falls back to declared paths, probe returns git_unverified
	idx := NewPendingIndex([]Task{t1})
	snapNoRepo := Snapshot{Rev: 1, Repos: map[string]Repo{}}
	r := idx.Blocker(t.Context(), snapNoRepo, t2, PartSpec{Key: "R1", Paths: []string{"a.go"}}, nil)
	if r == nil || r.Code != "git_unverified" || r.Next != "check_git" {
		t.Fatalf("expected git_unverified for missing repo path, got %+v", r)
	}
	// Second call hits diffCache negative entry
	if r2 := idx.Blocker(t.Context(), snapNoRepo, t2, PartSpec{Key: "R1", Paths: []string{"a.go"}}, nil); r2 == nil || r2.Code != "git_unverified" {
		t.Fatalf("expected git_unverified on cached fallback, got %+v", r2)
	}

	// Custom workingCopy returning error
	idx2 := NewPendingIndex([]Task{t1})
	wcErr := func(context.Context, Snapshot, Task) (string, string, error) {
		return "", "", errors.New("boom")
	}
	if r := idx2.Blocker(t.Context(), snapNoRepo, t2, PartSpec{Key: "R1", Paths: []string{"a.go"}}, wcErr); r == nil || r.Code != "git_unverified" || !strings.Contains(r.Message, "boom") {
		t.Fatalf("expected git_unverified with boom, got %+v", r)
	}

	// Custom workingCopy returning empty branch/head
	idx3 := NewPendingIndex([]Task{t1})
	wcEmpty := func(context.Context, Snapshot, Task) (string, string, error) {
		return "", "", nil
	}
	if r := idx3.Blocker(t.Context(), snapNoRepo, t2, PartSpec{Key: "R1", Paths: []string{"a.go"}}, wcEmpty); r == nil || r.Code != "git_unverified" {
		t.Fatalf("expected git_unverified for empty branch/head, got %+v", r)
	}
}

func TestStackBaseForPartScoringAndFormatting(t *testing.T) {
	t.Parallel()

	snap := Snapshot{} // no local git repo -> skips Verify

	// Empty repo -> nil
	if sb := StackBaseForPart(t.Context(), snap, Task{Number: 1}, PartSpec{Key: "R2"}); sb != nil {
		t.Fatalf("expected nil stack base for empty repo, got %+v", sb)
	}

	// Score precedence: explicit dep (3) > path overlap (2) > lower PartOrder (1); tie-break by highest PartOrder.
	task := Task{
		Number: 5, Repo: "r", Branch: "main",
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"a.go"}, Commits: map[string]string{"r": "1111111aaaa"}, Due: []string{"r"}},
			{Key: "R2", State: "accepted", Paths: []string{"b.go"}, Commits: map[string]string{"r": "2222222bbbb"}, Due: []string{"r"}},
			{Key: "R3", State: "accepted", Paths: []string{"c.go"}, Commits: map[string]string{"r": "3333333cccc"}, Due: []string{"r"}},
			{Key: "R4", State: "missing", Paths: []string{"b.go"}, Depends: []string{"vrn-5:r1"}},
			{Key: "R5", State: "missing", Paths: []string{"b.go"}},
			{Key: "R6", State: "missing", Paths: []string{"unrelated.go"}},
		},
		History: []Review{
			{ID: 1, Key: "R1", Commits: map[string]string{"r": "1111111aaaa"}, Checkout: &Checkout{Branch: "feat/r1"}},
		},
	}

	// R4 explicitly depends on VRN-5:R1 (score 3) even though R2 overlaps paths (score 2) and R3 has higher order (score 1)
	sb4 := StackBaseForPart(t.Context(), snap, task, task.Parts[3])
	if sb4 == nil || sb4.Part != "R1" || sb4.Branch != "feat/r1" || !strings.Contains(sb4.Hint, "ветка feat/r1") {
		t.Fatalf("expected R1 with branch for R4, got %+v", sb4)
	}

	// R5 overlaps R2 (score 2) > R3 lower order (score 1); R2 has no branch -> uses SHA
	sb5 := StackBaseForPart(t.Context(), snap, task, task.Parts[4])
	if sb5 == nil || sb5.Part != "R2" || sb5.Branch != "" || !strings.Contains(sb5.Command, "2222222bbbb") || !strings.Contains(sb5.Hint, "2222222)") {
		t.Fatalf("expected R2 with SHA fallback for R5, got %+v", sb5)
	}

	// R6 has no dep and no overlap -> picks highest PartOrder among lower accepted parts (R3)
	sb6 := StackBaseForPart(t.Context(), snap, task, task.Parts[5])
	if sb6 == nil || sb6.Part != "R3" {
		t.Fatalf("expected R3 by PartOrder for R6, got %+v", sb6)
	}

	// R1 (lowest order) with only higher accepted parts and no dep/overlap -> score 0 -> nil
	taskOnlyHigher := Task{
		Number: 6, Repo: "r", Branch: "main",
		Parts: []PartSpec{
			{Key: "R1", State: "missing", Paths: []string{"x.go"}},
			{Key: "R2", State: "accepted", Paths: []string{"y.go"}, Commits: map[string]string{"r": "abcdef1"}, Due: []string{"r"}},
		},
	}
	if sb := StackBaseForPart(t.Context(), snap, taskOnlyHigher, taskOnlyHigher.Parts[0]); sb != nil {
		t.Fatalf("expected nil stack base when only higher-order unrelated part exists, got %+v", sb)
	}
}

func TestResolveTargetHeadAndCheckPartPathDrift(t *testing.T) {
	repo := initTestRepo(t)
	initialSHA := gitRun(t, repo, "rev-parse", "HEAD")

	// Rename old.go -> renamed.go on main
	gitRun(t, repo, "mv", "old.go", "renamed.go")
	gitRun(t, repo, "commit", "-m", "rename old.go")
	mainHead := gitRun(t, repo, "rev-parse", "HEAD")

	snap := Snapshot{
		Rev:   9,
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
	}
	task := Task{Number: 10, Repo: "repo", Branch: "main"}
	cache := TargetHeadCache{}

	if got := ResolveTargetHead(t.Context(), snap, Task{}, cache); got != "" {
		t.Fatalf("expected empty head for empty repo, got %q", got)
	}
	if got := ResolveTargetHead(t.Context(), snap, task, cache); got != mainHead {
		t.Fatalf("ResolveTargetHead = %q, want %q", got, mainHead)
	}
	if got := ResolveTargetHead(t.Context(), snap, task, cache); got != mainHead {
		t.Fatalf("cached ResolveTargetHead = %q, want %q", got, mainHead)
	}
	if got := ResolveTargetHead(t.Context(), snap, Task{Number: 11, Repo: "repo", Branch: "nonexistent"}, cache); got != "" {
		t.Fatalf("expected empty head for nonexistent branch, got %q", got)
	}

	// Drift detected on main for old.go
	reason := CheckPartPathDrift(t.Context(), snap, task, PartSpec{Key: "R1", Paths: []string{"old.go"}}, nil, cache)
	if reason == nil || reason.Code != "plan_path_drift" || reason.Next != "replan" {
		t.Fatalf("expected plan_path_drift reason, got %+v", reason)
	}
	// Using stackBase at initialSHA where old.go still exists -> no drift
	if reason := CheckPartPathDrift(t.Context(), snap, task, PartSpec{Key: "R1", Paths: []string{"old.go"}}, &StackBase{SHA: initialSHA}, cache); reason != nil {
		t.Fatalf("expected no drift when stackBase still has old.go, got %+v", reason)
	}
	// Empty paths / empty repo -> nil
	if reason := CheckPartPathDrift(t.Context(), snap, task, PartSpec{Key: "R1"}, nil, cache); reason != nil {
		t.Fatalf("expected nil drift for empty paths, got %+v", reason)
	}
	if reason := CheckPartPathDrift(t.Context(), Snapshot{}, task, PartSpec{Key: "R1", Paths: []string{"old.go"}}, nil, cache); reason != nil {
		t.Fatalf("expected nil drift for missing repoPath, got %+v", reason)
	}
}

func TestFormatPathDriftAndBuildUnblockVariants(t *testing.T) {
	t.Parallel()

	drifts := []gitcheck.PathDrift{
		{Path: "a.go", Kind: "renamed", NewPath: "b.go"},
		{Path: "c.go", Kind: "deleted"},
	}
	if got := FormatPathDriftList(drifts); got != "a.go -> b.go, c.go (удалён)" {
		t.Fatalf("FormatPathDriftList = %q", got)
	}

	snap := Snapshot{Rev: 42}
	t1 := Task{Number: 1, Parts: []PartSpec{{Key: "R1", Paths: []string{"pkg/a.go"}}, {Key: "R2", Paths: []string{"pkg/"}}}}
	t2 := Task{Number: 2, Parts: []PartSpec{{Key: "R1", Paths: []string{"pkg/"}}, {Key: "R2", Paths: []string{"pkg/a.go"}}}}
	byKey := map[string]Task{"VRN-1": t1, "VRN-2": t2}

	// Empty reasons
	if txt, u := BuildUnblock(snap, t1, t1.Parts[0], nil, byKey, nil); txt != "" || u != nil {
		t.Fatalf("expected empty unblock for no reasons, got %q %+v", txt, u)
	}

	// plan_path_drift takes priority over earlier reason and appends to text
	txt, u := BuildUnblock(snap, t1, t1.Parts[0], []Reason{
		{Code: "git_unverified"},
		{Code: "plan_path_drift", Drifts: drifts},
	}, byKey, nil)
	if u == nil || u.Action != "replan_path_drift" || !strings.Contains(txt, "a.go -> b.go") {
		t.Fatalf("expected replan_path_drift, got txt=%q u=%+v", txt, u)
	}

	// pending_result accepted with same-task stackBase -> stack_on_branch
	sb := &StackBase{Part: "R1", Command: "git worktree add ...", Hint: "stack hint"}
	_, u = BuildUnblock(snap, t1, t1.Parts[1], []Reason{
		{Code: "pending_result", Status: "accepted", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-1", Part: "R1"}},
	}, byKey, sb)
	if u == nil || u.Action != "stack_on_branch" || u.Target != "R1" {
		t.Fatalf("expected stack_on_branch, got %+v", u)
	}

	// pending_result accepted from another task -> merge_accepted
	_, u = BuildUnblock(snap, t1, t1.Parts[0], []Reason{
		{Code: "pending_result", Status: "accepted", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-2", Part: "R2"}},
	}, byKey, sb)
	if u == nil || u.Action != "merge_accepted" || u.Target != "VRN-2:R2" {
		t.Fatalf("expected merge_accepted, got %+v", u)
	}

	// pending_result review -> wait_review
	_, u = BuildUnblock(snap, t1, t1.Parts[0], []Reason{
		{Code: "pending_result", Status: "review", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-2", Part: "R2"}},
	}, byKey, nil)
	if u == nil || u.Action != "wait_review" {
		t.Fatalf("expected wait_review, got %+v", u)
	}

	// path_conflict where self is file and compatible owner is broad dir -> targets owner
	_, u = BuildUnblock(snap, t1, t1.Parts[0], []Reason{
		{Code: "path_conflict", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "compatible_part", Task: "VRN-2", Part: "R1"}},
	}, byKey, nil)
	if u == nil || u.Action != "narrow_scope" || u.Target != "VRN-2:R1" {
		t.Fatalf("expected narrow_scope targeting VRN-2:R1, got %+v", u)
	}

	// critical_l3 with and without letter
	_, u = BuildUnblock(snap, t1, t1.Parts[0], []Reason{{Code: "critical_l3", Letter: 77}}, byKey, nil)
	if u == nil || u.Action != "wait_review" || u.Target != "msg-77" || !strings.Contains(u.Command, "77") {
		t.Fatalf("expected critical_l3 msg-77, got %+v", u)
	}
	_, u = BuildUnblock(snap, t1, t1.Parts[0], []Reason{{Code: "critical_l3"}}, byKey, nil)
	if u == nil || u.Command != "" {
		t.Fatalf("expected critical_l3 without letter to have empty command, got %+v", u)
	}

	// dependency with stackBase -> stack_on_branch; without -> wait_review
	_, u = BuildUnblock(snap, t1, t1.Parts[1], []Reason{{Code: "dependency", Depends: []string{"R1"}, Status: "review"}}, byKey, sb)
	if u == nil || u.Action != "stack_on_branch" {
		t.Fatalf("expected dependency+stackBase -> stack_on_branch, got %+v", u)
	}
	_, u = BuildUnblock(snap, t1, t1.Parts[1], []Reason{{Code: "dependency", Depends: []string{"R1"}, Status: "review"}}, byKey, nil)
	if u == nil || u.Action != "wait_review" {
		t.Fatalf("expected dependency without stackBase -> wait_review, got %+v", u)
	}
}

func TestBuildUnblockHintAllOverlapAndReasonBranches(t *testing.T) {
	t.Parallel()

	snap := Snapshot{Rev: 15}
	t1 := Task{Number: 1, Parts: []PartSpec{
		{Key: "R1", Paths: []string{"pkg/"}},
		{Key: "R2", Paths: []string{"pkg/a.go"}},
	}}
	t2 := Task{Number: 2, Parts: []PartSpec{
		{Key: "R1", Paths: []string{"pkg/"}},
		{Key: "R2", Paths: []string{"pkg/a.go"}},
	}}
	byKey := map[string]Task{"VRN-1": t1, "VRN-2": t2}

	cases := []struct {
		name    string
		part    PartSpec
		reason  Reason
		wantSub string
	}{
		{"nil owner", t1.Parts[0], Reason{Code: "path_conflict"}, ""},
		{"my dir vs owner file", t1.Parts[0], Reason{Code: "path_conflict", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "active_run", Task: "VRN-2", Part: "R2"}}, "сузьте каталог pkg/"},
		{"my dir vs owner dir", t1.Parts[0], Reason{Code: "path_conflict", Paths: []string{"pkg/"}, Owner: &Owner{Kind: "active_run", Task: "VRN-2", Part: "R1"}}, "без пересечения с VRN-2 R1"},
		{"my file vs owner dir compatible", t1.Parts[1], Reason{Code: "path_conflict", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "compatible_part", Task: "VRN-2", Part: "R1"}}, "ещё не запущенной VRN-2 R1"},
		{"my file vs owner dir active", t1.Parts[1], Reason{Code: "path_conflict", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "active_run", Task: "VRN-2", Part: "R1"}}, "перекрыт широким каталогом"},
		{"file vs file active_run", t1.Parts[1], Reason{Code: "path_conflict", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "active_run", Task: "VRN-2", Part: "R2", Holder: "w1"}}, "занят активным запуском"},
		{"file vs file pending_result", t1.Parts[1], Reason{Code: "pending_result", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "pending_result", Task: "VRN-2", Part: "R2"}}, "занят ожидающим результатом"},
		{"file vs file compatible_part", t1.Parts[1], Reason{Code: "path_conflict", Paths: []string{"pkg/a.go"}, Owner: &Owner{Kind: "compatible_part", Task: "VRN-2", Part: "R2"}}, "выполняйте последовательно"},
		{"openspec_not_ready", t1.Parts[1], Reason{Code: "openspec_not_ready", Providers: []string{"R1"}, Files: []string{"openspec/a.yaml"}}, "OpenSpec"},
		{"holder_busy", t1.Parts[1], Reason{Code: "holder_busy", Holder: "h1", Owner: &Owner{Task: "VRN-2", Part: "R1"}}, "исполнителя h1"},
	}

	for _, tc := range cases {
		single := BuildUnblockHint(snap, t1, tc.part, []Reason{tc.reason}, byKey)
		got := BuildUnblockHint(snap, t1, tc.part, []Reason{tc.reason, tc.reason}, byKey)
		if tc.wantSub == "" {
			if got != "" {
				t.Errorf("%s: expected empty hint, got %q", tc.name, got)
			}
			continue
		}
		if !strings.Contains(got, tc.wantSub) {
			t.Errorf("%s: hint %q does not contain %q", tc.name, got, tc.wantSub)
		}
		if got != single {
			t.Errorf("%s: duplicate hint was not deduplicated: %q vs %q", tc.name, got, single)
		}
	}
}
