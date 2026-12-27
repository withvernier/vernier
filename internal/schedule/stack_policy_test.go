package schedule

import (
	"slices"
	"testing"
)

func TestStackPolicyHelperPredicates(t *testing.T) {
	t.Parallel()

	current := Task{ID: "cur", Number: 20, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve"}
	partNoDeps := PartSpec{Key: "R1", State: "missing", Paths: []string{"pkg/a.go"}}
	partWithPartDep := PartSpec{Key: "R1", State: "missing", Paths: []string{"pkg/a.go"}, Depends: []string{" vrn-10:r1 "}}
	partWithTaskDep := PartSpec{Key: "R1", State: "missing", Paths: []string{"pkg/a.go"}, Depends: []string{"VRN-10"}}

	acceptedR1 := PartSpec{Key: "R1", State: "accepted", Paths: []string{"pkg/a.go"}}

	cases := []struct {
		name  string
		part  PartSpec
		other Task
		want  bool
	}{
		{
			name:  "same task incomplete results_due allowed",
			part:  partNoDeps,
			other: Task{ID: "cur", Number: 20, State: "results_due", Parts: []PartSpec{acceptedR1, {Key: "R2", State: "missing"}}},
			want:  true,
		},
		{
			name:  "cross task merge_due allowed",
			part:  partNoDeps,
			other: Task{ID: "t10", Number: 10, State: "merge_due", Parts: []PartSpec{acceptedR1}},
			want:  true,
		},
		{
			name:  "cross task empty state all accepted allowed",
			part:  partNoDeps,
			other: Task{ID: "t10", Number: 10, State: "", Parts: []PartSpec{acceptedR1}},
			want:  true,
		},
		{
			name:  "cross task incomplete epic with missing sibling blocked",
			part:  partNoDeps,
			other: Task{ID: "t10", Number: 10, State: "results_due", Parts: []PartSpec{acceptedR1, {Key: "R2", State: "missing"}}},
			want:  false,
		},
		{
			name:  "cross task incomplete epic with returned sibling blocked",
			part:  partNoDeps,
			other: Task{ID: "t10", Number: 10, State: "results_due", Parts: []PartSpec{acceptedR1, {Key: "R2", State: "returned"}}},
			want:  false,
		},
		{
			name:  "cross task incomplete epic with stale sibling blocked",
			part:  partNoDeps,
			other: Task{ID: "t10", Number: 10, State: "results_due", Parts: []PartSpec{acceptedR1, {Key: "R2", State: "stale"}}},
			want:  false,
		},
		{
			name:  "cross task incomplete epic with review sibling blocked",
			part:  partNoDeps,
			other: Task{ID: "t10", Number: 10, State: "results_due", Parts: []PartSpec{acceptedR1, {Key: "R2", State: "review"}}},
			want:  false,
		},
		{
			name:  "cross task checks_due blocked even when all parts accepted",
			part:  partNoDeps,
			other: Task{ID: "t10", Number: 10, State: "checks_due", Parts: []PartSpec{acceptedR1}},
			want:  false,
		},
		{
			name:  "cross task incomplete epic with explicit part depends allowed",
			part:  partWithPartDep,
			other: Task{ID: "t10", Number: 10, State: "results_due", Parts: []PartSpec{acceptedR1, {Key: "R2", State: "missing"}}},
			want:  true,
		},
		{
			name:  "cross task incomplete epic with explicit task depends allowed",
			part:  partWithTaskDep,
			other: Task{ID: "t10", Number: 10, State: "results_due", Parts: []PartSpec{acceptedR1, {Key: "R2", State: "returned"}}},
			want:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := canCrossTaskStackCandidate(current, tc.part, tc.other, acceptedR1); got != tc.want {
				t.Fatalf("canCrossTaskStackCandidate() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStackPolicyBlocksImplicitCrossTaskStackOnIncompleteEpic(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-10-r1", mainHead)
	shaEpicR1 := commitTestFile(t, repo, "pkg/shared.go", "package pkg\n// epic r1\n")
	gitRun(t, repo, "checkout", "main")

	for _, siblingState := range []string{"missing", "returned", "stale", "review"} {
		t.Run("epic_sibling_"+siblingState, func(t *testing.T) {
			epic := Task{
				ID: "epic-10", Number: 10, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{
					{Key: "R1", State: "accepted", Paths: []string{"pkg/shared.go"}, Commits: map[string]string{"repo": shaEpicR1}, Due: []string{"repo"}},
					{Key: "R2", State: siblingState, Paths: []string{"pkg/epic_r2.go"}},
				},
				History: []Review{{
					ID: 10, Plan: 1, Key: "R1", Commits: map[string]string{"repo": shaEpicR1},
					Checkout: &Checkout{Branch: "feat/vrn-10-r1", Base: mainHead},
				}},
			}
			other := Task{
				ID: "task-20", Number: 20, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/shared.go"}}},
			}
			snap := Snapshot{Rev: 1, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{epic, other}}

			if sb := StackBaseForPart(t.Context(), snap, other, other.Parts[0]); sb != nil {
				t.Fatalf("expected nil stack base when overlapping incomplete epic (%s), got %+v", siblingState, sb)
			}

			adm, err := Assess(t.Context(), snap, "", Options{})
			if err != nil {
				t.Fatalf("Assess: %v", err)
			}
			for _, el := range adm.Eligible {
				if el.Task == "VRN-20" {
					t.Fatalf("VRN-20 must not be eligible via implicit stacking on incomplete epic: %+v", el)
				}
			}
			var foundWait *Waiting
			for i := range adm.Waiting {
				if adm.Waiting[i].Task == "VRN-20" && adm.Waiting[i].Part == "R1" {
					foundWait = &adm.Waiting[i]
					break
				}
			}
			if foundWait == nil {
				t.Fatalf("expected VRN-20:R1 in Waiting, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
			}
			if foundWait.StackBase != nil {
				t.Fatalf("expected nil StackBase on waiting VRN-20:R1, got %+v", foundWait.StackBase)
			}
			if len(foundWait.Reasons) == 0 || foundWait.Reasons[0].Code != "pending_result" {
				t.Fatalf("expected pending_result reason, got %+v", foundWait.Reasons)
			}
		})
	}
}

func TestStackPolicyAllowsMergeDueAndExplicitDepAndSameTask(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-10-r1", mainHead)
	shaEpicR1 := commitTestFile(t, repo, "pkg/epic.go", "package pkg\n// epic r1\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-11-r1", mainHead)
	shaMergeDue := commitTestFile(t, repo, "pkg/ready.go", "package pkg\n// merge due\n")
	gitRun(t, repo, "checkout", "main")

	epic := Task{
		ID: "epic-10", Number: 10, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/epic.go"}, Commits: map[string]string{"repo": shaEpicR1}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"pkg/epic_r2.go"}, Depends: []string{"R1"}},
		},
		History: []Review{{
			ID: 10, Plan: 1, Key: "R1", Commits: map[string]string{"repo": shaEpicR1},
			Checkout: &Checkout{Branch: "feat/vrn-10-r1", Base: mainHead},
		}},
	}
	mergeDue := Task{
		ID: "ready-11", Number: 11, Repo: "repo", Branch: "main", State: "merge_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/ready.go"}, Commits: map[string]string{"repo": shaMergeDue}, Due: []string{"repo"}},
		},
		History: []Review{{
			ID: 11, Plan: 1, Key: "R1", Commits: map[string]string{"repo": shaMergeDue},
			Checkout: &Checkout{Branch: "feat/vrn-11-r1", Base: mainHead},
		}},
	}
	onMergeDue := Task{
		ID: "task-21", Number: 21, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/ready.go"}}},
	}
	withExplicitDep := Task{
		ID: "task-22", Number: 22, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/epic.go"}, Depends: []string{"VRN-10:R1"}}},
	}
	snap := Snapshot{
		Rev:   2,
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{epic, mergeDue, onMergeDue, withExplicitDep},
	}

	// 1. Same-task stacking (R1 -> R2 inside incomplete results_due epic) remains allowed.
	sbSame := StackBaseForPart(t.Context(), snap, epic, epic.Parts[1])
	if sbSame == nil || sbSame.Part != "R1" || sbSame.SHA != shaEpicR1 {
		t.Fatalf("same-task stack base = %+v, want R1 (%s)", sbSame, shaEpicR1)
	}

	// 2. Implicit cross-task stacking onto merge_due task is allowed.
	sbMergeDue := StackBaseForPart(t.Context(), snap, onMergeDue, onMergeDue.Parts[0])
	if sbMergeDue == nil || sbMergeDue.Part != "VRN-11:R1" || sbMergeDue.SHA != shaMergeDue {
		t.Fatalf("merge_due stack base = %+v, want VRN-11:R1 (%s)", sbMergeDue, shaMergeDue)
	}

	// 3. Explicit cross-task -depends onto incomplete epic part is allowed.
	sbDep := StackBaseForPart(t.Context(), snap, withExplicitDep, withExplicitDep.Parts[0])
	if sbDep == nil || sbDep.Part != "VRN-10:R1" || sbDep.SHA != shaEpicR1 {
		t.Fatalf("explicit-dep stack base = %+v, want VRN-10:R1 (%s)", sbDep, shaEpicR1)
	}
}

func TestStackPolicyBlocksMixedDiamondWithIncompleteEpicAndChecksDue(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-10-r1", mainHead)
	shaEpic := commitTestFile(t, repo, "pkg/epic.go", "package pkg\n// epic\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-11-r1", mainHead)
	shaReady := commitTestFile(t, repo, "pkg/ready.go", "package pkg\n// ready\n")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-12-r1", mainHead)
	shaChecks := commitTestFile(t, repo, "pkg/checks.go", "package pkg\n// checks_due\n")
	gitRun(t, repo, "checkout", "main")

	epic := Task{
		ID: "epic-10", Number: 10, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/epic.go"}, Commits: map[string]string{"repo": shaEpic}, Due: []string{"repo"}},
			{Key: "R2", State: "missing", Paths: []string{"pkg/other.go"}},
		},
		History: []Review{{
			ID: 10, Plan: 1, Key: "R1", Commits: map[string]string{"repo": shaEpic},
			Checkout: &Checkout{Branch: "feat/vrn-10-r1", Base: mainHead},
		}},
	}
	ready := Task{
		ID: "ready-11", Number: 11, Repo: "repo", Branch: "main", State: "merge_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/ready.go"}, Commits: map[string]string{"repo": shaReady}, Due: []string{"repo"}},
		},
		History: []Review{{
			ID: 11, Plan: 1, Key: "R1", Commits: map[string]string{"repo": shaReady},
			Checkout: &Checkout{Branch: "feat/vrn-11-r1", Base: mainHead},
		}},
	}
	checksDue := Task{
		ID: "checks-12", Number: 12, Repo: "repo", Branch: "main", State: "checks_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{
			{Key: "R1", State: "accepted", Paths: []string{"pkg/checks.go"}, Commits: map[string]string{"repo": shaChecks}, Due: []string{"repo"}},
		},
		History: []Review{{
			ID: 12, Plan: 1, Key: "R1", Commits: map[string]string{"repo": shaChecks},
			Checkout: &Checkout{Branch: "feat/vrn-12-r1", Base: mainHead},
		}},
	}

	// Overlaps both merge_due VRN-11 and incomplete epic VRN-10 without explicit dep -> blocked (no partial/diamond stack).
	overlapBoth := Task{
		ID: "task-30", Number: 30, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/epic.go", "pkg/ready.go"}}},
	}
	// Same overlap, but explicitly depends on VRN-10:R1 -> diamond of VRN-10:R1 + VRN-11:R1 allowed.
	overlapBothWithDep := Task{
		ID: "task-31", Number: 31, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/epic.go", "pkg/ready.go"}, Depends: []string{"VRN-10:R1"}}},
	}
	// Overlaps checks_due task without explicit dep -> blocked.
	overlapChecks := Task{
		ID: "task-32", Number: 32, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"pkg/checks.go"}}},
	}

	snap := Snapshot{
		Rev:   3,
		Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		Tasks: []Task{epic, ready, checksDue, overlapBoth, overlapBothWithDep, overlapChecks},
	}

	if sb := StackBaseForPart(t.Context(), snap, overlapBoth, overlapBoth.Parts[0]); sb != nil {
		t.Fatalf("expected nil stack base when diamond includes disallowed incomplete epic, got %+v", sb)
	}
	sbAllowed := StackBaseForPart(t.Context(), snap, overlapBothWithDep, overlapBothWithDep.Parts[0])
	if sbAllowed == nil || sbAllowed.Part != "VRN-10:R1" || sbAllowed.SHA != shaEpic || !slices.Equal(sbAllowed.ExtraParents, []string{shaReady}) {
		t.Fatalf("expected diamond stack base VRN-10:R1 + [%s], got %+v", shaReady, sbAllowed)
	}
	if sb := StackBaseForPart(t.Context(), snap, overlapChecks, overlapChecks.Parts[0]); sb != nil {
		t.Fatalf("expected nil stack base when overlapping checks_due task without explicit dep, got %+v", sb)
	}
}
