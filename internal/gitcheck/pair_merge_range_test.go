package gitcheck

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func findIntegrationBySHA(t *testing.T, plans []Integration, sha string) Integration {
	t.Helper()
	for _, p := range plans {
		if p.SHA == sha {
			return p
		}
	}
	t.Fatalf("integration plan for %s not found in %+v", sha[:7], plans)
	return Integration{}
}

func makeAcceptedRange(t *testing.T, repo Repository, base, tip string, commits []string) *AcceptedPairRange {
	t.Helper()
	treeSHA, err := repo.CommitTreeSHA(t.Context(), tip)
	if err != nil {
		t.Fatalf("CommitTreeSHA(%s): %v", tip[:7], err)
	}
	return &AcceptedPairRange{
		BaseSHA: base,
		TipSHA:  tip,
		TreeSHA: treeSHA,
		Commits: slices.Clone(commits),
	}
}

func TestIntegrationsPairRangeScopedCoverageAndLegacyStrictMode(t *testing.T) {
	repo, base := initPairRangeRepo(t)
	runPairGit(t, repo.Path, "switch", "-c", "pair/multi")

	var shas []string
	for _, rel := range []string{"notes/1.md", "notes/2.md", "notes/3.md", "notes/4.md", "notes/5.md"} {
		shas = append(shas, commitInRepo(t, repo.Path, rel, rel+"\n", "step "+rel))
	}
	tip := shas[len(shas)-1]
	acceptedRange := makeAcceptedRange(t, repo, base, tip, shas)

	// 1. Legacy strict mode (AcceptedRange == nil): multi-commit branch stops on unapproved parent.
	legacyPlans := repo.Integrations(t.Context(), map[string]*Candidate{
		tip: {Branches: []string{"pair/multi"}, Tasks: []string{"VRN-10"}},
	}, nil)
	legacy := findIntegrationBySHA(t, legacyPlans, tip)
	if legacy.MergeMode != "" || len(legacy.Warnings) == 0 || !strings.Contains(legacy.Warnings[0], "без подтверждённой приёмки") {
		t.Fatalf("expected legacy strict rejection on unapproved parent, got %+v", legacy)
	}

	// 2. Single-commit and multi-commit AcceptedRange succeed cleanly without adding intermediates to pending.
	singleTip := shas[0]
	runPairGit(t, repo.Path, "branch", "pair/single", singleTip)
	singlePlans := repo.Integrations(t.Context(), map[string]*Candidate{
		singleTip: {
			Branches:      []string{"pair/single"},
			Tasks:         []string{"VRN-9"},
			AcceptedRange: makeAcceptedRange(t, repo, base, singleTip, shas[:1]),
		},
	}, nil)
	singlePlan := findIntegrationBySHA(t, singlePlans, singleTip)
	if singlePlan.MergeMode != MergeModeFastForward || len(singlePlan.Warnings) != 0 || !slices.Equal(singlePlan.Commits, []string{singleTip}) {
		t.Fatalf("unexpected single-commit pair plan: %+v", singlePlan)
	}

	// 3. Intermediate SHA from pair/multi MUST NOT count as accepted for another task/branch.
	runPairGit(t, repo.Path, "switch", "-c", "feat/other", shas[1])
	otherTip := commitInRepo(t, repo.Path, "other/x.md", "other\n", "other task on intermediate")

	bothPlans := repo.Integrations(t.Context(), map[string]*Candidate{
		tip: {
			Branches:      []string{"pair/multi"},
			Tasks:         []string{"VRN-10"},
			AcceptedRange: acceptedRange,
		},
		otherTip: {
			Branches: []string{"feat/other"},
			Tasks:    []string{"VRN-11"},
		},
	}, nil)
	pairPlan := findIntegrationBySHA(t, bothPlans, tip)
	if pairPlan.MergeMode != MergeModeFastForward || len(pairPlan.Warnings) != 0 || len(pairPlan.Commits) != 5 || !slices.Equal(pairPlan.Tasks, []string{"VRN-10"}) {
		t.Fatalf("expected clean 5-commit pair plan, got %+v", pairPlan)
	}
	otherPlan := findIntegrationBySHA(t, bothPlans, otherTip)
	if otherPlan.MergeMode != "" || len(otherPlan.Warnings) == 0 || !strings.Contains(otherPlan.Warnings[0], "без подтверждённой приёмки") {
		t.Fatalf("expected other branch rooted at intermediate SHA to be rejected, got %+v", otherPlan)
	}

	// Even when the other branch itself has a 1-commit AcceptedRange on top of shas[1], shas[1] is still unapproved for it.
	scopedOtherPlans := repo.Integrations(t.Context(), map[string]*Candidate{
		tip: {
			Branches:      []string{"pair/multi"},
			Tasks:         []string{"VRN-10"},
			AcceptedRange: acceptedRange,
		},
		otherTip: {
			Branches:      []string{"feat/other"},
			Tasks:         []string{"VRN-11"},
			AcceptedRange: makeAcceptedRange(t, repo, shas[1], otherTip, []string{otherTip}),
		},
	}, nil)
	otherScoped := findIntegrationBySHA(t, scopedOtherPlans, otherTip)
	if otherScoped.MergeMode != "" || len(otherScoped.Warnings) == 0 || !strings.Contains(otherScoped.Warnings[0], "без подтверждённой приёмки") {
		t.Fatalf("expected scoped pair on foreign intermediate SHA to be rejected, got %+v", otherScoped)
	}
}

func TestIntegrationsPairRangeRejectsTamperedTreeHistoryMergeBlockedAndShallow(t *testing.T) {
	repo, base := initPairRangeRepo(t)
	runPairGit(t, repo.Path, "switch", "-c", "pair/check")

	c1 := commitInRepo(t, repo.Path, "notes/1.md", "1\n", "c1")
	c2 := commitInRepo(t, repo.Path, "notes/2.md", "2\n", "c2")
	c3 := commitInRepo(t, repo.Path, "notes/3.md", "3\n", "c3")
	valid := makeAcceptedRange(t, repo, base, c3, []string{c1, c2, c3})

	t.Run("tampered tree_sha", func(t *testing.T) {
		bad := *valid
		bad.TreeSHA = strings.Repeat("0", 40)
		plans := repo.Integrations(t.Context(), map[string]*Candidate{
			c3: {Branches: []string{"pair/check"}, Tasks: []string{"VRN-20"}, AcceptedRange: &bad},
		}, nil)
		got := findIntegrationBySHA(t, plans, c3)
		if got.MergeMode != "" || len(got.Warnings) == 0 || !strings.Contains(got.Warnings[0], "tree_sha") {
			t.Fatalf("expected tree_sha mismatch warning, got %+v", got)
		}
	})

	t.Run("tampered commit list", func(t *testing.T) {
		bad := *valid
		bad.Commits = []string{c1, c3}
		plans := repo.Integrations(t.Context(), map[string]*Candidate{
			c3: {Branches: []string{"pair/check"}, Tasks: []string{"VRN-21"}, AcceptedRange: &bad},
		}, nil)
		got := findIntegrationBySHA(t, plans, c3)
		if got.MergeMode != "" || len(got.Warnings) == 0 || !strings.Contains(got.Warnings[0], "не совпадает") {
			t.Fatalf("expected commit list mismatch warning, got %+v", got)
		}
	})

	t.Run("tip mismatch", func(t *testing.T) {
		bad := *valid
		bad.TipSHA = c2
		plans := repo.Integrations(t.Context(), map[string]*Candidate{
			c3: {Branches: []string{"pair/check"}, Tasks: []string{"VRN-22"}, AcceptedRange: &bad},
		}, nil)
		got := findIntegrationBySHA(t, plans, c3)
		if got.MergeMode != "" || len(got.Warnings) == 0 || !strings.Contains(got.Warnings[0], "не совпадает") {
			t.Fatalf("expected tip mismatch warning, got %+v", got)
		}
	})

	t.Run("blocked intermediate commit", func(t *testing.T) {
		plans := repo.Integrations(t.Context(), map[string]*Candidate{
			c3: {Branches: []string{"pair/check"}, Tasks: []string{"VRN-23"}, AcceptedRange: valid},
		}, map[string]string{
			c2: "VRN-9 (R1), результат вернули на доработку.",
		})
		got := findIntegrationBySHA(t, plans, c3)
		if got.MergeMode != "" || len(got.Warnings) == 0 || !strings.Contains(got.Warnings[0], "вернули на доработку") {
			t.Fatalf("expected blocked commit warning, got %+v", got)
		}
	})

	t.Run("merge commit inside range", func(t *testing.T) {
		runPairGit(t, repo.Path, "switch", "-c", "pair/side", base)
		side := commitInRepo(t, repo.Path, "notes/side.md", "side\n", "side")
		runPairGit(t, repo.Path, "switch", "-c", "pair/merged", base)
		mainline := commitInRepo(t, repo.Path, "notes/mainline.md", "mainline\n", "mainline")
		runPairGit(t, repo.Path, "merge", "--no-ff", "pair/side", "-m", "merge side")
		mergeTip := runPairGit(t, repo.Path, "rev-parse", "HEAD")
		mergeRange := makeAcceptedRange(t, repo, base, mergeTip, []string{side, mainline, mergeTip})

		plans := repo.Integrations(t.Context(), map[string]*Candidate{
			mergeTip: {Branches: []string{"pair/merged"}, Tasks: []string{"VRN-24"}, AcceptedRange: mergeRange},
		}, nil)
		got := findIntegrationBySHA(t, plans, mergeTip)
		if got.MergeMode != "" || len(got.Warnings) == 0 || !strings.Contains(got.Warnings[0], "merge-коммит") {
			t.Fatalf("expected merge commit warning, got %+v", got)
		}
	})

	t.Run("shallow repository", func(t *testing.T) {
		shallowDir := filepath.Join(t.TempDir(), "shallow")
		runPairGit(t, repo.Path, "clone", "--depth=1", "--branch", "pair/check", "file://"+repo.Path, shallowDir)
		runPairGit(t, shallowDir, "branch", "main", "HEAD")
		shallowRepo := Repository{Key: "shallow", Path: shallowDir, Branch: "main"}
		plans := shallowRepo.Integrations(t.Context(), map[string]*Candidate{
			c3: {Branches: []string{"pair/check"}, Tasks: []string{"VRN-25"}, AcceptedRange: valid},
		}, nil)
		got := findIntegrationBySHA(t, plans, c3)
		if got.MergeMode != "" || len(got.Warnings) == 0 || !strings.Contains(got.Warnings[0], "полную историю") {
			t.Fatalf("expected shallow history warning, got %+v", got)
		}
	})
}

func TestIntegrationsPairRangeMainShiftThreeWayAndConflict(t *testing.T) {
	repo, base := initPairRangeRepo(t)
	runPairGit(t, repo.Path, "switch", "-c", "pair/shift")

	var shas []string
	for _, rel := range []string{"notes/1.md", "notes/2.md", "notes/3.md", "notes/4.md"} {
		shas = append(shas, commitInRepo(t, repo.Path, rel, "pair-"+rel+"\n", "step "+rel))
	}
	tip := shas[len(shas)-1]
	acceptedRange := makeAcceptedRange(t, repo, base, tip, shas)

	// Non-conflicting shift on main -> three_way merge ready.
	runPairGit(t, repo.Path, "switch", "main")
	commitInRepo(t, repo.Path, "unrelated.txt", "main moved\n", "main clean shift")

	cleanPlans := repo.Integrations(t.Context(), map[string]*Candidate{
		tip: {Branches: []string{"pair/shift"}, Tasks: []string{"VRN-30"}, AcceptedRange: acceptedRange},
	}, nil)
	clean := findIntegrationBySHA(t, cleanPlans, tip)
	if clean.MergeMode != MergeModeThreeWay || len(clean.Warnings) != 0 || len(clean.Conflicts) != 0 || len(clean.Commits) != 4 {
		t.Fatalf("expected clean three_way plan for 4-commit pair, got %+v", clean)
	}

	// Conflicting shift on main -> conflict reported and MergeMode empty.
	commitInRepo(t, repo.Path, "notes/1.md", "main conflicting content\n", "main conflict")
	conflictPlans := repo.Integrations(t.Context(), map[string]*Candidate{
		tip: {Branches: []string{"pair/shift"}, Tasks: []string{"VRN-30"}, AcceptedRange: acceptedRange},
	}, nil)
	conf := findIntegrationBySHA(t, conflictPlans, tip)
	if conf.MergeMode != "" || len(conf.Warnings) == 0 || !slices.Contains(conf.Conflicts, "notes/1.md") {
		t.Fatalf("expected conflict on notes/1.md, got %+v", conf)
	}
}
