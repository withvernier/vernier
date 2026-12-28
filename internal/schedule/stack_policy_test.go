package schedule

import (
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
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

func TestStackBaseFreshnessAgainstMainPreventsVRN1288R3Deadlock(t *testing.T) {
	repo := initTestRepo(t)
	commitTestFile(t, repo, "go.mod", "module vernier\n")
	commitTestFile(t, repo, "internal/agentcli/deskclient/retry.go", "package deskclient\nfunc Retry() int { return 1 }\n")
	m0 := gitRun(t, repo, "rev-parse", "main")

	// R2 branches from M0 and modifies go.mod (accepted).
	gitRun(t, repo, "checkout", "-b", "feat/vrn-1288-r2", m0)
	shaR2 := commitTestFile(t, repo, "go.mod", "module vernier\n// r2\n")

	// Main advances to M1 modifying retry.go (which is in R3.Paths, not R2.Paths).
	gitRun(t, repo, "checkout", "main")
	m1 := commitTestFile(t, repo, "internal/agentcli/deskclient/retry.go", "package deskclient\nfunc Retry() int { return 2 }\n")

	task := Task{
		ID: "vrn-1288", Number: 1288, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{
			{Key: "R2", State: "accepted", Paths: []string{"go.mod"}, Commits: map[string]string{"repo": shaR2}, Due: []string{"repo"}},
			{Key: "R3", State: "missing", Paths: []string{"go.mod", "internal/agentcli/deskclient/retry.go"}, Depends: []string{"R2"}},
			{Key: "R4", State: "missing", Paths: []string{"go.mod", "pkg/unrelated.go"}, Depends: []string{"R2"}},
		},
		History: []Review{{
			ID: 100, Plan: 1, Key: "R2", Commits: map[string]string{"repo": shaR2},
			Checkout: &Checkout{Branch: "feat/vrn-1288-r2", Base: m0},
		}},
	}
	snap := Snapshot{Rev: 10, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{task}}

	// R3 touches retry.go modified on main -> StackBase must join main (M1) into VerifiedStack parents.
	sbR3 := StackBaseForPart(t.Context(), snap, task, task.Parts[1])
	if sbR3 == nil || sbR3.Part != "R2" || sbR3.SHA != shaR2 || sbR3.Branch != "" || !slices.Equal(sbR3.ExtraParents, []string{m1}) {
		t.Fatalf("R3 stack base = %+v, want R2 (%s) + ExtraParents=[%s] with empty Branch", sbR3, shaR2, m1)
	}
	if !strings.Contains(sbR3.Command, shaR2) || !strings.Contains(sbR3.Command, "merge --no-ff --no-edit "+m1) {
		t.Fatalf("unexpected R3 stack command: %q", sbR3.Command)
	}

	// Control: R4 does not overlap retry.go changed on main -> stays plain single-parent R2 stack base.
	sbR4 := StackBaseForPart(t.Context(), snap, task, task.Parts[2])
	if sbR4 == nil || sbR4.Part != "R2" || sbR4.SHA != shaR2 || sbR4.Branch != "feat/vrn-1288-r2" || len(sbR4.ExtraParents) != 0 {
		t.Fatalf("R4 control stack base = %+v, want plain R2 (%s, feat/vrn-1288-r2)", sbR4, shaR2)
	}

	// Assess must keep R3 eligible with the refreshed join base.
	adm, err := Assess(t.Context(), snap, "", Options{})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	var foundR3 *Part
	for i := range adm.Eligible {
		if adm.Eligible[i].Task == "VRN-1288" && adm.Eligible[i].Part == "R3" {
			foundR3 = &adm.Eligible[i]
			break
		}
	}
	if foundR3 == nil || foundR3.StackBase == nil || !slices.Equal(foundR3.StackBase.ExtraParents, []string{m1}) {
		t.Fatalf("expected VRN-1288:R3 eligible with main in ExtraParents, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
	}

	// End-to-end submit verification: commit R3 on top of canonical Vernier stack v1 (shaR2 + M1)
	// must pass CheckCandidate and CheckDiff without conflict against main.
	gitRepo := gitcheck.Repository{Key: "repo", Path: repo, Branch: "main"}
	batch := gitRepo.CheckBatchCompatibility(t.Context(), shaR2, []gitcheck.Integration{{SHA: m1, CanMerge: true}})
	if len(batch.Compatible) != 1 || batch.CombinedTreeOID == "" {
		t.Fatalf("CheckBatchCompatibility failed: %+v", batch)
	}
	stamp := gitRun(t, repo, "show", "-s", "--format=%ct", shaR2, "--")
	cmd := gitcmd.Repo{Path: repo}.IsolatedCommand(t.Context(), "commit-tree", batch.CombinedTreeOID, "-p", shaR2, "-p", m1, "-m", "Vernier stack v1")
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		prefix := "GIT_" + role + "_"
		cmd.Env = append(cmd.Env, prefix+"NAME=Vernier Stack", prefix+"EMAIL=stack@vernier.local", prefix+"DATE=@"+stamp+" +0000")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("commit-tree Vernier stack v1: %v\n%s", err, out)
	}
	stackSHA := strings.TrimSpace(string(out))

	gitRun(t, repo, "checkout", "-b", "feat/vrn-1288-r3", stackSHA)
	shaR3 := commitTestFile(t, repo, "internal/agentcli/deskclient/retry.go", "package deskclient\nfunc Retry() int { return 3 }\n")
	gitRun(t, repo, "checkout", "main")

	if _, err := gitRepo.CheckCandidate(t.Context(), "feat/vrn-1288-r3", shaR3, map[string]bool{shaR2: true}, true); err != nil {
		t.Fatalf("CheckCandidate on Vernier stack v1 (R2+main) failed: %v", err)
	}
	if err := gitRepo.CheckDiff(t.Context(), stackSHA, shaR3, task.Parts[1].Paths); err != nil {
		t.Fatalf("CheckDiff on R3 failed: %v", err)
	}
}

func TestStackPolicyBlocksReturnedPartOnIncompleteCrossTaskDepVRN1306R1(t *testing.T) {
	repo := initTestRepo(t)
	mainHead := gitRun(t, repo, "rev-parse", "main")

	gitRun(t, repo, "checkout", "-b", "feat/vrn-1302-r5", mainHead)
	shaR5 := commitTestFile(t, repo, "internal/coordinator/runner_process.go", "package coordinator\n// r5\n")
	gitRun(t, repo, "checkout", "-b", "feat/vrn-1302-r3", mainHead)
	shaR3 := commitTestFile(t, repo, "pkg/r3.go", "package pkg\n// r3\n")
	gitRun(t, repo, "checkout", "-b", "feat/vrn-1302-r6", mainHead)
	shaR6 := commitTestFile(t, repo, "pkg/r6.go", "package pkg\n// r6\n")
	gitRun(t, repo, "checkout", "main")

	depTask := Task{
		ID: "vrn-1302", Number: 1302, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{
			{Key: "R3", State: "missing", Paths: []string{"pkg/r3.go"}},
			{Key: "R5", State: "accepted", Paths: []string{"internal/coordinator/runner_process.go"}, Commits: map[string]string{"repo": shaR5}, Due: []string{"repo"}},
			{Key: "R6", State: "missing", Paths: []string{"pkg/r6.go"}},
		},
		History: []Review{{
			ID: 3500, Plan: 1, Key: "R5", Commits: map[string]string{"repo": shaR5},
			Checkout: &Checkout{Branch: "feat/vrn-1302-r5", Base: mainHead},
		}},
	}
	returnedTask := Task{
		ID: "vrn-1306", Number: 1306, Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
		Parts: []PartSpec{{
			Key: "R1", State: "returned",
			Paths:   []string{"internal/coordinator/runner_process.go"},
			Depends: []string{"VRN-1302:R5"},
		}},
		History: []Review{{
			ID: 3629, Plan: 1, Key: "R1", Decision: "return",
			Checkout: &Checkout{Branch: "coord/vrn-1306-r1", Base: shaR5},
		}},
	}

	// While VRN-1302 is incomplete (R3/R6 missing), returned VRN-1306 R1 must not re-stack on VRN-1302:R5.
	snapBlocked := Snapshot{Rev: 20, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{depTask, returnedTask}}
	if sb := StackBaseForPart(t.Context(), snapBlocked, returnedTask, returnedTask.Parts[0]); sb != nil {
		t.Fatalf("expected nil stack base for returned VRN-1306 R1 on incomplete VRN-1302, got %+v", sb)
	}
	admBlocked, err := Assess(t.Context(), snapBlocked, "", Options{})
	if err != nil {
		t.Fatalf("Assess(blocked): %v", err)
	}
	for _, el := range admBlocked.Eligible {
		if el.Task == "VRN-1306" {
			t.Fatalf("returned VRN-1306 R1 must not be eligible while VRN-1302 is incomplete: %+v", el)
		}
	}

	// Once VRN-1302 completes all parts and enters merge_due, VRN-1306 R1 unblocks cleanly.
	depReady := depTask
	depReady.State = "merge_due"
	depReady.Parts = []PartSpec{
		{Key: "R3", State: "accepted", Paths: []string{"pkg/r3.go"}, Commits: map[string]string{"repo": shaR3}, Due: []string{"repo"}},
		{Key: "R5", State: "accepted", Paths: []string{"internal/coordinator/runner_process.go"}, Commits: map[string]string{"repo": shaR5}, Due: []string{"repo"}},
		{Key: "R6", State: "accepted", Paths: []string{"pkg/r6.go"}, Commits: map[string]string{"repo": shaR6}, Due: []string{"repo"}},
	}
	snapReady := Snapshot{Rev: 21, Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}}, Tasks: []Task{depReady, returnedTask}}
	sbReady := StackBaseForPart(t.Context(), snapReady, returnedTask, returnedTask.Parts[0])
	if sbReady == nil || sbReady.Part != "VRN-1302:R5" || sbReady.SHA != shaR5 {
		t.Fatalf("expected stack base VRN-1302:R5 (%s) after dep becomes merge_due, got %+v", shaR5, sbReady)
	}

	// After VRN-1302:R5 merges into main, VRN-1306 R1 becomes eligible directly on main (nil StackBase).
	gitRun(t, repo, "merge", "--ff-only", shaR5)
	admMerged, err := Assess(t.Context(), snapReady, "", Options{})
	if err != nil {
		t.Fatalf("Assess(merged): %v", err)
	}
	if len(admMerged.Eligible) != 1 || admMerged.Eligible[0].Task != "VRN-1306" || admMerged.Eligible[0].StackBase != nil {
		t.Fatalf("expected VRN-1306 R1 eligible on main after merge, got eligible=%+v waiting=%+v", admMerged.Eligible, admMerged.Waiting)
	}
}
