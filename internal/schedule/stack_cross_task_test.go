package schedule

import (
	"slices"
	"strings"
	"testing"
)

func makeCrossTaskAccepted(id string, num int64, prefix, branch, partKey, sha, checkoutBranch, base string, paths ...string) Task {
	return Task{
		ID: id, Number: num, TaskPrefix: prefix, Repo: "repo", Branch: branch, State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{
			Key: partKey, State: "accepted", Paths: paths, Commits: map[string]string{"repo": sha}, Due: []string{"repo"},
		}},
		History: []Review{{
			ID: num, Plan: 1, Key: partKey, Commits: map[string]string{"repo": sha},
			Checkout: &Checkout{Branch: checkoutBranch, Base: base},
		}},
	}
}

func TestCrossTaskStackBaseSingleOverlap(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-10-r1", mainHead)
	shaA := commitTestFile(t, repo, "pkg/a.go", "package pkg\n// a\n")
	gitRun(t, repo, "checkout", "main")

	t1 := makeCrossTaskAccepted("t1", 10, "", "main", "R1", shaA, "feat/vrn-10-r1", mainHead, "pkg/a.go")
	t2 := Task{
		ID: "t2", Number: 20, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/a.go"}}},
	}
	snap := Snapshot{Rev: 1, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{t1, t2}}

	sb := StackBaseForPart(t.Context(), snap, t2, t2.Parts[0])
	if sb == nil || sb.Part != "VRN-10:R1" || sb.SHA != shaA || sb.Branch != "feat/vrn-10-r1" || len(sb.ExtraParents) != 0 {
		t.Fatalf("stack base = %+v, want VRN-10:R1 (%s, feat/vrn-10-r1)", sb, shaA)
	}
	adm, err := Assess(t.Context(), snap, "", Options{})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if len(adm.Eligible) != 1 || adm.Eligible[0].Task != "VRN-20" || adm.Eligible[0].Part != "R1" || len(adm.Waiting) != 0 {
		t.Fatalf("expected only VRN-20:R1 eligible, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
	if got := adm.Eligible[0].StackBase; got == nil || got.Part != "VRN-10:R1" || got.SHA != shaA {
		t.Fatalf("eligible StackBase = %+v, want VRN-10:R1 (%s)", got, shaA)
	}
}

func TestCrossTaskStackBaseDiamondOrderInvariance(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-10-r1", mainHead)
	shaA := commitTestFile(t, repo, "pkg/a.go", "package pkg\n// a\n")
	gitRun(t, repo, "checkout", "-b", "feat/vrn-20-r1", mainHead)
	shaB := commitTestFile(t, repo, "pkg/b.go", "package pkg\n// b\n")
	gitRun(t, repo, "checkout", "main")

	t1 := makeCrossTaskAccepted("t1", 10, "", "main", "R1", shaA, "feat/vrn-10-r1", mainHead, "pkg/a.go")
	t2 := makeCrossTaskAccepted("t2", 20, "", "main", "R1", shaB, "feat/vrn-20-r1", mainHead, "pkg/b.go")
	t3 := Task{
		ID: "t3", Number: 30, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/a.go", "pkg/b.go"}}},
	}

	snapForward := Snapshot{Rev: 2, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{t1, t2, t3}}
	snapReverse := Snapshot{Rev: 2, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{t3, t2, t1}}

	sb1 := StackBaseForPart(t.Context(), snapForward, t3, t3.Parts[0])
	sb2 := StackBaseForPart(t.Context(), snapReverse, t3, t3.Parts[0])
	if sb1 == nil || sb1.Part != "VRN-10:R1" || sb1.SHA != shaA || !slices.Equal(sb1.ExtraParents, []string{shaB}) {
		t.Fatalf("forward diamond stack base = %+v, want VRN-10:R1 (%s) + [%s]", sb1, shaA, shaB)
	}
	if sb2 == nil || sb2.Part != sb1.Part || sb2.SHA != sb1.SHA || !slices.Equal(sb2.ExtraParents, sb1.ExtraParents) {
		t.Fatalf("order-invariance failed: forward=%+v reverse=%+v", sb1, sb2)
	}
	if !strings.Contains(sb1.Command, shaA) || !strings.Contains(sb1.Command, "merge --no-ff --no-edit "+shaB) {
		t.Fatalf("unexpected diamond command: %q", sb1.Command)
	}
	adm, err := Assess(t.Context(), snapReverse, "", Options{})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if len(adm.Eligible) != 1 || adm.Eligible[0].Task != "VRN-30" || len(adm.Waiting) != 0 {
		t.Fatalf("expected only VRN-30:R1 eligible, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
}

func TestCrossTaskStackBaseDiamondMixed(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-10-r1", mainHead)
	shaA := commitTestFile(t, repo, "pkg/a.go", "package pkg\n// a\n")
	gitRun(t, repo, "checkout", "-b", "feat/vrn-20-r1", mainHead)
	shaB := commitTestFile(t, repo, "pkg/b.go", "package pkg\n// b\n")
	gitRun(t, repo, "checkout", "main")

	t1 := makeCrossTaskAccepted("t1", 10, "", "main", "R1", shaA, "feat/vrn-10-r1", mainHead, "pkg/a.go")
	t2 := makeCrossTaskAccepted("t2", 20, "", "main", "R1", shaB, "feat/vrn-20-r1", mainHead, "pkg/b.go")
	t2.Parts = append(t2.Parts, PartSpec{Key: "R2", State: "missing", Paths: []string{"pkg/a.go", "pkg/c.go"}, Depends: []string{"R1"}})
	snap := Snapshot{Rev: 3, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{t1, t2}}

	sb := StackBaseForPart(t.Context(), snap, t2, t2.Parts[1])
	if sb == nil || sb.Part != "R1" || sb.SHA != shaB || !slices.Equal(sb.ExtraParents, []string{shaA}) {
		t.Fatalf("mixed diamond stack base = %+v, want R1 (%s) + [%s]", sb, shaB, shaA)
	}
	adm, err := Assess(t.Context(), snap, "", Options{})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if len(adm.Eligible) != 1 || adm.Eligible[0].Task != "VRN-20" || adm.Eligible[0].Part != "R2" || len(adm.Waiting) != 0 {
		t.Fatalf("expected VRN-20:R2 eligible, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
}

func TestCrossTaskStackBaseDiamondConflict(t *testing.T) {
	repo := initTestRepo(t)
	base := commitTestFile(t, repo, "shared.txt", "base\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-10-r1", base)
	shaA := commitTestFile(t, repo, "shared.txt", "from A\n")
	gitRun(t, repo, "checkout", "-b", "feat/vrn-20-r1", base)
	shaB := commitTestFile(t, repo, "shared.txt", "from B\n")
	gitRun(t, repo, "checkout", "main")

	t1 := makeCrossTaskAccepted("t1", 10, "", "main", "R1", shaA, "feat/vrn-10-r1", base, "shared.txt")
	t2 := makeCrossTaskAccepted("t2", 20, "", "main", "R1", shaB, "feat/vrn-20-r1", base, "shared.txt")
	t3 := Task{
		ID: "t3", Number: 30, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"shared.txt"}}},
	}
	snap := Snapshot{Rev: 4, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{t1, t2, t3}}

	if sb := StackBaseForPart(t.Context(), snap, t3, t3.Parts[0]); sb != nil {
		t.Fatalf("expected nil stack base for conflicting cross-task branches, got %+v", sb)
	}
	adm, err := Assess(t.Context(), snap, "", Options{})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if len(adm.Eligible) != 0 || len(adm.Waiting) != 1 || adm.Waiting[0].Reasons[0].Code != "pending_result" {
		t.Fatalf("expected VRN-30:R1 blocked with pending_result, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}
}

func TestCrossTaskStackBaseExplicitDep(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-10-r1", mainHead)
	shaA := commitTestFile(t, repo, "pkg/a.go", "package pkg\n")
	gitRun(t, repo, "checkout", "main")

	t1 := makeCrossTaskAccepted("t1", 10, "", "main", "R1", shaA, "feat/vrn-10-r1", mainHead, "pkg/a.go")
	t2 := Task{
		ID: "t2", Number: 20, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/b.go"}, Depends: []string{"VRN-10:R1"}}},
	}
	snap := Snapshot{Rev: 5, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{t1, t2}}

	sb := StackBaseForPart(t.Context(), snap, t2, t2.Parts[0])
	if sb == nil || sb.Part != "VRN-10:R1" || sb.SHA != shaA {
		t.Fatalf("expected cross-task dep stack base VRN-10:R1 (%s), got %+v", shaA, sb)
	}
	idx := NewPendingIndex(snap.Tasks)
	if reason := idx.BlockerWithStackBase(t.Context(), snap, t2, t2.Parts[0], sb, nil); reason != nil {
		t.Fatalf("expected nil blocker when cross-task dep is covered by stackBase, got %+v", reason)
	}
	if reason := idx.BlockerWithStackBase(t.Context(), snap, t2, t2.Parts[0], nil, nil); reason == nil || reason.Code != "pending_result" {
		t.Fatalf("expected pending_result when cross-task dep is uncovered, got %+v", reason)
	}
}

func TestCrossTaskStackBaseIsolationAndPrefix(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/acme-10-r1", mainHead)
	shaA := commitTestFile(t, repo, "pkg/a.go", "package pkg\n")
	gitRun(t, repo, "checkout", "main")

	t1 := makeCrossTaskAccepted("t1", 10, "ACME", "main", "R1", shaA, "feat/acme-10-r1", mainHead, "pkg/a.go")
	tUnrelated := Task{
		ID: "t2", Number: 20, TaskPrefix: "ACME", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R2", State: "missing", Paths: []string{"pkg/z.go"}}},
	}
	tOverlap := Task{
		ID: "t3", Number: 30, TaskPrefix: "ACME", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/a.go"}}},
	}
	tOtherBranch := Task{
		ID: "t4", Number: 40, TaskPrefix: "ACME", Repo: "repo", Branch: "feat/other", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/a.go"}}},
	}
	snap := Snapshot{
		Rev: 6, TaskPrefix: "ACME",
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{t1, tUnrelated, tOverlap, tOtherBranch},
	}

	if sb := StackBaseForPart(t.Context(), snap, tUnrelated, tUnrelated.Parts[0]); sb != nil {
		t.Fatalf("unrelated cross-task R2 must not stack on ACME-10:R1, got %+v", sb)
	}
	if sb := StackBaseForPart(t.Context(), snap, tOtherBranch, tOtherBranch.Parts[0]); sb != nil {
		t.Fatalf("different branch task must not stack on main task, got %+v", sb)
	}
	sb := StackBaseForPart(t.Context(), snap, tOverlap, tOverlap.Parts[0])
	if sb == nil || sb.Part != "ACME-10:R1" || sb.SHA != shaA {
		t.Fatalf("expected custom-prefix stack base ACME-10:R1 (%s), got %+v", shaA, sb)
	}

	tReview := Task{
		ID: "t5", Number: 50, TaskPrefix: "ACME", Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "review", Paths: []string{"pkg/a.go"}, Commits: map[string]string{"repo": shaA}, Due: []string{"repo"}}},
	}
	snapReview := snap
	snapReview.Tasks = append(slices.Clone(snap.Tasks), tReview)
	if sbRev := StackBaseForPart(t.Context(), snapReview, tOverlap, tOverlap.Parts[0]); sbRev != nil {
		t.Fatalf("expected nil stack base when SHA also has review state, got %+v", sbRev)
	}
}
