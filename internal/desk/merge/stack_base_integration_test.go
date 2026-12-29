package merge

import (
	"strings"
	"testing"

	"vernier/internal/schedule"
)

func buildStackBaseTestTask(r1SHA, r2SHA, r2State, r1Base, r2Base string, r3Paths []string) schedule.Task {
	return schedule.Task{
		ID:      "t1",
		Number:  1,
		Title:   "P1 · stack base scenario",
		Kind:    "work",
		Repo:    "repo",
		Branch:  "main",
		State:   "results_due",
		Verdict: "approve",
		Plan:    1,
		Parts: []schedule.PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"docs/"}, Commits: map[string]string{"repo": r1SHA}, Due: []string{"repo"}},
			{Key: "R2", State: r2State, Paths: []string{"tests/"}, Depends: []string{"R1"}, Commits: map[string]string{"repo": r2SHA}, Due: []string{"repo"}},
			{Key: "R3", State: "missing", Paths: r3Paths, Depends: []string{"R1"}},
		},
		History: []schedule.Review{
			{ID: 1, Plan: 1, Key: "R1", Commits: map[string]string{"repo": r1SHA}, Checkout: &schedule.Checkout{Branch: "feat/vrn-1-r1", Base: r1Base}},
			{ID: 2, Plan: 1, Key: "R2", Commits: map[string]string{"repo": r2SHA}, Checkout: &schedule.Checkout{Branch: "feat/vrn-1-r2", Base: r2Base}},
		},
	}
}

func stackBaseSnapshot(repoPath string, task schedule.Task) schedule.Snapshot {
	return schedule.Snapshot{
		Rev:   10,
		Repos: map[string]schedule.Repo{"repo": {Path: repoPath, Branch: "main"}},
		Tasks: []schedule.Task{task},
	}
}

func TestStackBaseIntegrationLinearStack(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	mainHead := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/vrn-1-r1", mainHead)
	shaA := commitFile("docs/plan.md", "# plan\n")

	runGit("switch", "-c", "feat/vrn-1-r2", shaA)
	shaB := commitFile("tests/a.go", "package tests\n")

	runGit("switch", "-c", "feat/vrn-1-r3-from-b", shaB)
	runGit("switch", "-c", "feat/vrn-1-r3-from-a", shaA)
	runGit("switch", "main")

	task := buildStackBaseTestTask(shaA, shaB, "accepted", mainHead, shaA, []string{"tests/"})
	snap := stackBaseSnapshot(repo.Path, task)

	sb := schedule.StackBaseForPart(t.Context(), snap, task, task.Parts[2])
	if sb == nil || sb.Part != "R2" || sb.SHA != shaB {
		t.Fatalf("StackBaseForPart = %+v, want R2 (%s)", sb, shaB)
	}

	adm, err := schedule.Assess(t.Context(), snap, "", schedule.Options{})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(adm.Eligible) != 1 || adm.Eligible[0].Part != "R3" || adm.Eligible[0].StackBase == nil || adm.Eligible[0].StackBase.SHA != shaB {
		t.Fatalf("expected R3 eligible with StackBase=%s, got eligible=%+v waiting=%+v", shaB, adm.Eligible, adm.Waiting)
	}

	pendingParts := []PendingPart{
		{task: "t1", number: 1, part: "R1", state: "accepted", sha: shaA, paths: []string{"docs/"}},
		{task: "t1", number: 1, part: "R2", state: "accepted", sha: shaB, paths: []string{"tests/"}},
	}

	// Branch from B passes EvaluateCandidate.
	candFromB := Candidate{Action: "start", Task: "t1", Part: "R3", Branch: "feat/vrn-1-r3-from-b", SHA: shaB}
	if _, err := EvaluateCandidate(t.Context(), candFromB, repo, []string{"tests/"}, pendingParts, false); err != nil {
		t.Fatalf("EvaluateCandidate from B failed unexpectedly: %v", err)
	}

	// Control: branch from A is rejected due to overlap on tests/a.go.
	candFromA := Candidate{Action: "start", Task: "t1", Part: "R3", Branch: "feat/vrn-1-r3-from-a", SHA: shaA}
	if _, err := EvaluateCandidate(t.Context(), candFromA, repo, []string{"tests/"}, pendingParts, false); err == nil || !strings.Contains(err.Error(), "tests/a.go") {
		t.Fatalf("expected overlap error on tests/a.go from A, got: %v", err)
	}
}

func TestStackBaseIntegrationDivergingBranchesBlocksBeforeDispatch(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	mainHead := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/vrn-1-r1", mainHead)
	shaA := commitFile("docs/plan.md", "# plan\n")

	runGit("switch", "-c", "feat/vrn-1-r2", mainHead)
	shaB := commitFile("tests/a.go", "package tests\n")
	runGit("switch", "main")

	task := buildStackBaseTestTask(shaA, shaB, "accepted", mainHead, mainHead, []string{"tests/"})
	snap := stackBaseSnapshot(repo.Path, task)

	if sb := schedule.StackBaseForPart(t.Context(), snap, task, task.Parts[2]); sb != nil {
		t.Fatalf("expected nil StackBaseForPart on diverging branches, got %+v", sb)
	}

	adm, err := schedule.Assess(t.Context(), snap, "", schedule.Options{})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(adm.Eligible) != 0 || len(adm.Waiting) != 1 || adm.Waiting[0].Part != "R3" {
		t.Fatalf("expected R3 waiting, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
	r := adm.Waiting[0].Reasons[0]
	if r.Code != "pending_result" || r.Next != "wait_merge" {
		t.Fatalf("expected pending_result/wait_merge, got %+v", r)
	}
}

func TestStackBaseIntegrationUnacceptedReviewDescendantBlocked(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	mainHead := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/vrn-1-r1", mainHead)
	shaA := commitFile("docs/plan.md", "# plan\n")

	runGit("switch", "-c", "feat/vrn-1-r2", shaA)
	shaB := commitFile("tests/a.go", "package tests\n")
	runGit("switch", "main")

	task := buildStackBaseTestTask(shaA, shaB, "review", mainHead, shaA, []string{"tests/"})
	snap := stackBaseSnapshot(repo.Path, task)

	if sb := schedule.StackBaseForPart(t.Context(), snap, task, task.Parts[2]); sb != nil && sb.SHA == shaB {
		t.Fatalf("StackBaseForPart must not select review commit B: %+v", sb)
	}

	adm, err := schedule.Assess(t.Context(), snap, "", schedule.Options{})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(adm.Eligible) != 0 || len(adm.Waiting) != 1 || adm.Waiting[0].Part != "R3" {
		t.Fatalf("expected R3 waiting on review R2, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
	r := adm.Waiting[0].Reasons[0]
	if r.Code != "pending_result" || r.Next != "wait_review" {
		t.Fatalf("expected pending_result/wait_review, got %+v", r)
	}
}

func TestStackBaseIntegrationUnacceptedIntermediateCommitRejected(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	mainHead := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/vrn-1-r1", mainHead)
	shaA := commitFile("docs/plan.md", "# plan\n")

	runGit("switch", "-c", "feat/vrn-1-r2", shaA)
	shaU := commitFile("tmp/unaccepted.txt", "unreviewed\n")
	shaB := commitFile("tests/a.go", "package tests\n")
	runGit("switch", "main")

	task := buildStackBaseTestTask(shaA, shaB, "accepted", mainHead, shaU, []string{"tests/"})
	snap := stackBaseSnapshot(repo.Path, task)

	if sb := schedule.StackBaseForPart(t.Context(), snap, task, task.Parts[2]); sb != nil {
		t.Fatalf("StackBaseForPart must reject lineage with unaccepted commit U, got %+v", sb)
	}

	adm, err := schedule.Assess(t.Context(), snap, "", schedule.Options{})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(adm.Eligible) != 0 || len(adm.Waiting) != 1 || adm.Waiting[0].Part != "R3" {
		t.Fatalf("expected R3 blocked before dispatch, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
	if adm.Waiting[0].Reasons[0].Code != "pending_result" {
		t.Fatalf("expected pending_result blocker, got %+v", adm.Waiting[0].Reasons)
	}
}

func TestStackBaseIntegrationOrphanHistoryRejected(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	mainHead := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/vrn-1-r1", mainHead)
	shaA := commitFile("docs/plan.md", "# plan\n")

	runGit("checkout", "--orphan", "feat/vrn-1-r2")
	runGit("rm", "-rf", "--quiet", ".")
	shaB := commitFile("tests/a.go", "package tests\n")
	runGit("switch", "main")

	task := buildStackBaseTestTask(shaA, shaB, "accepted", mainHead, "", []string{"tests/"})
	snap := stackBaseSnapshot(repo.Path, task)

	if sb := schedule.StackBaseForPart(t.Context(), snap, task, task.Parts[2]); sb != nil {
		t.Fatalf("StackBaseForPart must reject orphan history B, got %+v", sb)
	}

	adm, err := schedule.Assess(t.Context(), snap, "", schedule.Options{})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(adm.Eligible) != 0 || len(adm.Waiting) != 1 || adm.Waiting[0].Part != "R3" {
		t.Fatalf("expected R3 blocked on orphan R2, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
	if adm.Waiting[0].Reasons[0].Code != "pending_result" {
		t.Fatalf("expected pending_result blocker, got %+v", adm.Waiting[0].Reasons)
	}
}

func TestStackBaseIntegrationDivergingNonOverlappingScopeAllowed(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	mainHead := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/vrn-1-r1", mainHead)
	shaA := commitFile("docs/plan.md", "# plan\n")

	runGit("switch", "-c", "feat/vrn-1-r2", mainHead)
	shaB := commitFile("tests/a.go", "package tests\n")

	runGit("switch", "-c", "feat/vrn-1-r3", shaA)
	runGit("switch", "main")

	task := buildStackBaseTestTask(shaA, shaB, "accepted", mainHead, mainHead, []string{"pkg/c.go"})
	snap := stackBaseSnapshot(repo.Path, task)

	sb := schedule.StackBaseForPart(t.Context(), snap, task, task.Parts[2])
	if sb == nil || sb.Part != "R1" || sb.SHA != shaA {
		t.Fatalf("StackBaseForPart = %+v, want R1 (%s)", sb, shaA)
	}

	adm, err := schedule.Assess(t.Context(), snap, "", schedule.Options{})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(adm.Eligible) != 1 || adm.Eligible[0].Part != "R3" || adm.Eligible[0].StackBase == nil || adm.Eligible[0].StackBase.SHA != shaA {
		t.Fatalf("expected R3 eligible with StackBase=%s, got eligible=%+v waiting=%+v", shaA, adm.Eligible, adm.Waiting)
	}

	pendingParts := []PendingPart{
		{task: "t1", number: 1, part: "R1", state: "accepted", sha: shaA, paths: []string{"docs/"}},
		{task: "t1", number: 1, part: "R2", state: "accepted", sha: shaB, paths: []string{"tests/"}},
	}
	cand := Candidate{Action: "start", Task: "t1", Part: "R3", Branch: "feat/vrn-1-r3", SHA: shaA}
	if _, err := EvaluateCandidate(t.Context(), cand, repo, []string{"pkg/c.go"}, pendingParts, false); err != nil {
		t.Fatalf("EvaluateCandidate from A with non-overlapping scope failed: %v", err)
	}
}

func TestStackBaseIntegrationDivergenceConflictBlockedBeforeDispatch(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	commitFile("docs/plan.md", "base\n")
	baseHead := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/vrn-1-r1", baseHead)
	shaA := commitFile("docs/plan.md", "from r1\n")

	runGit("switch", "main")
	commitFile("docs/plan.md", "from main\n")

	task := schedule.Task{
		ID: "t1", Number: 1, Title: "P1 · conflict", Kind: "work", Repo: "repo", Branch: "main",
		State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []schedule.PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"docs/plan.md"}, Commits: map[string]string{"repo": shaA}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"docs/plan.md"}, Depends: []string{"R1"}},
		},
		History: []schedule.Review{
			{ID: 1, Plan: 1, Key: "R1", Commits: map[string]string{"repo": shaA}, Checkout: &schedule.Checkout{Branch: "feat/vrn-1-r1", Base: baseHead}},
		},
	}
	snap := stackBaseSnapshot(repo.Path, task)

	if sb := schedule.StackBaseForPart(t.Context(), snap, task, task.Parts[1]); sb != nil {
		t.Fatalf("expected nil stack base on DivergenceConflict with main, got %+v", sb)
	}
	adm, err := schedule.Assess(t.Context(), snap, "", schedule.Options{})
	if err != nil {
		t.Fatalf("Assess failed: %v", err)
	}
	if len(adm.Eligible) != 0 || len(adm.Waiting) != 1 || adm.Waiting[0].Part != "R2" {
		t.Fatalf("expected R2 blocked before dispatch, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
}

func TestStackBaseIntegrationDeltaStartAndSubmitAgainstStackedSiblings(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	mainHead := runGit("rev-parse", "main")

	// M0 -> shaA (R1 accepted, changes pkg/a.go)
	runGit("switch", "-c", "feat/r1", mainHead)
	shaA := commitFile("pkg/a.go", "package pkg\nfunc A() {}\n")

	// Scenario A: shaB (R2 accepted, stacked on shaA, broad scope pkg/, actually only changes pkg/b.go)
	runGit("switch", "-c", "feat/r2", shaA)
	shaB := commitFile("pkg/b.go", "package pkg\nfunc B() {}\n")

	// R3 starts on shaA with scope pkg/a.go -> must NOT fail due to R1's pkg/a.go in M0..shaB.
	runGit("switch", "-c", "feat/r3-start", shaA)
	pendingStart := []PendingPart{
		{task: "t1", number: 1, part: "R1", state: "accepted", sha: shaA, paths: []string{"pkg/"}},
		{task: "t1", number: 1, part: "R2", state: "accepted", sha: shaB, paths: []string{"pkg/"}},
	}
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "start", Task: "t1", Part: "R3", Branch: "feat/r3-start", SHA: shaA,
	}, repo, []string{"pkg/a.go"}, pendingStart, false); err != nil {
		t.Fatalf("Scenario A start R3 on shaA failed unexpectedly: %v", err)
	}

	// Control A: if R2 actually touched pkg/a.go on top of shaA, R3 start must fail.
	runGit("switch", "-c", "feat/r2-touch-a", shaA)
	shaBTouchA := commitFile("pkg/a.go", "package pkg\nfunc A() { _ = 1 }\n")
	pendingTouchA := []PendingPart{
		{task: "t1", number: 1, part: "R1", state: "accepted", sha: shaA, paths: []string{"pkg/"}},
		{task: "t1", number: 1, part: "R2", state: "accepted", sha: shaBTouchA, paths: []string{"pkg/"}},
	}
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "start", Task: "t1", Part: "R3", Branch: "feat/r3-start", SHA: shaA,
	}, repo, []string{"pkg/a.go"}, pendingTouchA, false); err == nil || !strings.Contains(err.Error(), "pkg/a.go") {
		t.Fatalf("expected overlap on pkg/a.go when R2 modified pkg/a.go, got: %v", err)
	}

	// Scenario B: parallel R3 stacked on shaA is in review (pkg/a.go); R2 (shaB, only pkg/b.go) submits.
	runGit("switch", "-c", "feat/r3-review", shaA)
	shaC := commitFile("pkg/a.go", "package pkg\nfunc A() { _ = 2 }\n")
	runGit("switch", "main")

	pendingSubmit := []PendingPart{
		{task: "t1", number: 1, part: "R1", state: "accepted", sha: shaA, paths: []string{"pkg/a.go"}},
		{task: "t1", number: 1, part: "R3", state: "review", sha: shaC, paths: []string{"pkg/a.go"}},
	}
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "submit", Task: "t1", Part: "R2", Branch: "feat/r2", SHA: shaB,
	}, repo, []string{"pkg/b.go"}, pendingSubmit, true); err != nil {
		t.Fatalf("Scenario B submit R2 against stacked review R3 failed unexpectedly: %v", err)
	}

	// Control B1: diverging R3 branched from main (not shaA) must still block R2 submit on pkg/a.go.
	runGit("switch", "-c", "feat/r3-diverge", mainHead)
	shaCDiverge := commitFile("pkg/a.go", "package pkg\nfunc A() { _ = 3 }\n")
	runGit("switch", "main")
	pendingDiverge := []PendingPart{
		{task: "t1", number: 1, part: "R1", state: "accepted", sha: shaA, paths: []string{"pkg/a.go"}},
		{task: "t1", number: 1, part: "R3", state: "review", sha: shaCDiverge, paths: []string{"pkg/a.go"}},
	}
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "submit", Task: "t1", Part: "R2", Branch: "feat/r2", SHA: shaB,
	}, repo, []string{"pkg/b.go"}, pendingDiverge, true); err == nil || !strings.Contains(err.Error(), "pkg/a.go") {
		t.Fatalf("expected diverging R3 to block R2 submit on pkg/a.go, got: %v", err)
	}

	// Control B2: if R2 stacked on shaA also modified pkg/a.go, submit must still be blocked by stacked R3.
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "submit", Task: "t1", Part: "R2", Branch: "feat/r2-touch-a", SHA: shaBTouchA,
	}, repo, []string{"pkg/b.go"}, pendingSubmit, true); err == nil || !strings.Contains(err.Error(), "pkg/a.go") {
		t.Fatalf("expected R2 touching pkg/a.go to be blocked by review R3, got: %v", err)
	}
}

func TestStackBaseIntegrationSubmitOnVerifiedStackWithNewerMain(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	commitFile("pkg/a.go", "package pkg\nconst A = 0\n")
	commitFile("pkg/b.go", "package pkg\nconst B = 0\n")
	commitFile("pkg/c.go", "package pkg\nconst C = 0\n")
	m0 := commitFile("pkg/d.go", "package pkg\nconst D = 0\n")

	// R1 (A) accepted from old M0; main moves forward to M1 touching pkg/c.go.
	runGit("switch", "-c", "feat/r1", m0)
	shaA := commitFile("pkg/a.go", "package pkg\nconst A = 1\n")

	runGit("switch", "main")
	m1 := commitFile("pkg/c.go", "package pkg\nconst C = 1\n")

	// Parallel accepted R2 (B) stacked on A (not in stack), edits pkg/a.go and pkg/b.go.
	shaB := commitFilesOnBranch(t, repo.Path, runGit, "feat/r2", shaA, "R2 touches a and b", map[string]string{
		"pkg/a.go": "package pkg\nconst A = 2\n",
		"pkg/b.go": "package pkg\nconst B = 1\n",
	})

	// Verified stack joining A (primary) + newer main M1 (extra), matching ensureFreshStackBaseAgainstTarget.
	stackSHA := createVerifiedStackCommit(t, repo, runGit, shaA, m1)
	runGit("switch", "-c", "feat/r3", stackSHA)
	shaC := commitFile("pkg/c.go", "package pkg\nconst C = 2\n")

	// Control 1: real overlap on pkg/b.go on top of verified stack.
	shaCTouchB := commitFilesOnBranch(t, repo.Path, runGit, "feat/r3-touch-b", stackSHA, "R3 touches c and b", map[string]string{
		"pkg/c.go": "package pkg\nconst C = 3\n",
		"pkg/b.go": "package pkg\nconst B = 9\n",
	})

	// Control 2: unshared accepted branch D included in stack, while parallel B2 on A touches pkg/d.go.
	runGit("switch", "-c", "feat/r4", m0)
	shaD := commitFile("pkg/d.go", "package pkg\nconst D = 1\n")
	stackWithD := createVerifiedStackCommit(t, repo, runGit, shaA, m1, shaD)
	runGit("switch", "-c", "feat/r3-with-d", stackWithD)
	shaCWithD := commitFile("pkg/c.go", "package pkg\nconst C = 4\n")
	runGit("switch", "-c", "feat/r2-touch-d", shaA)
	shaBTouchD := commitFile("pkg/d.go", "package pkg\nconst D = 2\n")

	// Control 3: unverified manual merge joining A and M1 (not Vernier stack v1).
	manualMerge := createManualMergeCommit(t, runGit, "feat/r3-manual-base", shaA, m1, "manual merge A and M1")
	runGit("switch", "-c", "feat/r3-manual", manualMerge)
	shaCManual := commitFile("pkg/c.go", "package pkg\nconst C = 5\n")
	runGit("switch", "main")

	pending := []PendingPart{
		{task: "t1", number: 1, part: "R1", state: "accepted", sha: shaA, paths: []string{"pkg/a.go"}},
		{task: "t1", number: 1, part: "R2", state: "accepted", sha: shaB, paths: []string{"pkg/"}},
	}

	// Main scenario: submit R3 on verified stack (A + newer main M1) passes against parallel accepted B on A.
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "submit", Task: "t1", Part: "R3", Branch: "feat/r3", SHA: shaC,
	}, repo, []string{"pkg/c.go"}, pending, true); err != nil {
		t.Fatalf("submit R3 on verified stack failed unexpectedly: %v", err)
	}

	// Control 1: real overlap on pkg/b.go must still fail.
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "submit", Task: "t1", Part: "R3", Branch: "feat/r3-touch-b", SHA: shaCTouchB,
	}, repo, []string{"pkg/c.go"}, pending, true); err == nil || !strings.Contains(err.Error(), "pkg/b.go") {
		t.Fatalf("expected overlap on pkg/b.go, got: %v", err)
	}

	// Control 2: unshared branch D in stack must block submit against peer touching pkg/d.go.
	pendingWithD := []PendingPart{
		{task: "t1", number: 1, part: "R1", state: "accepted", sha: shaA, paths: []string{"pkg/a.go"}},
		{task: "t1", number: 1, part: "R4", state: "accepted", sha: shaD, paths: []string{"pkg/d.go"}},
		{task: "t1", number: 1, part: "R2", state: "accepted", sha: shaBTouchD, paths: []string{"pkg/d.go"}},
	}
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "submit", Task: "t1", Part: "R3", Branch: "feat/r3-with-d", SHA: shaCWithD,
	}, repo, []string{"pkg/c.go"}, pendingWithD, true); err == nil || !strings.Contains(err.Error(), "pkg/d.go") {
		t.Fatalf("expected overlap on unshared branch pkg/d.go, got: %v", err)
	}

	// Control 3: unverified merge commit in stack history must fail closed.
	pendingManual := append([]PendingPart{
		{task: "t9", number: 9, part: "R1", state: "accepted", sha: manualMerge, paths: []string{"pkg/c.go"}},
	}, pending...)
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "submit", Task: "t1", Part: "R3", Branch: "feat/r3-manual", SHA: shaCManual,
	}, repo, []string{"pkg/c.go"}, pendingManual, true); err == nil || !strings.Contains(err.Error(), "pkg/a.go") {
		t.Fatalf("expected fail-closed overlap on pkg/a.go for unverified merge, got: %v", err)
	}

	// Control 4: after A is merged into main (A becomes ancestor of targetSHA, no longer in accepted), R3 still submits cleanly.
	runGit("switch", "main")
	runGit("merge", "--no-ff", "-m", "merge A into main", shaA)
	pendingAfterMergeA := []PendingPart{
		{task: "t1", number: 1, part: "R2", state: "accepted", sha: shaB, paths: []string{"pkg/"}},
	}
	if _, err := EvaluateCandidate(t.Context(), Candidate{
		Action: "submit", Task: "t1", Part: "R3", Branch: "feat/r3", SHA: shaC,
	}, repo, []string{"pkg/c.go"}, pendingAfterMergeA, true); err != nil {
		t.Fatalf("submit R3 after A merged into main failed unexpectedly: %v", err)
	}
}
