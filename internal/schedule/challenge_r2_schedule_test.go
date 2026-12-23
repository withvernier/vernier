package schedule

import (
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestC1PerBranchDerivedPolicyWithEmptyActiveBranch(t *testing.T) {
	repo := initTestRepo(t)
	commitTestFile(t, repo, derivedPolicyPath, "derived_paths:\n  - paths: [gen/]\n    regen: buf generate\n")
	gitRun(t, repo, "checkout", "-b", "release")
	commitTestFile(t, repo, derivedPolicyPath, "derived_paths:\n  - paths: [out/]\n    regen: buf generate\n")
	gitRun(t, repo, "checkout", "main")

	cases := []struct {
		name         string
		taskBranch   string
		activeBranch string
		path         string
		wantBoth     bool
	}{
		{name: "release_empty_active_gen", taskBranch: "release", activeBranch: "", path: "gen/x.go", wantBoth: false},
		{name: "release_empty_active_out", taskBranch: "release", activeBranch: "", path: "out/x.go", wantBoth: true},
		{name: "release_explicit_active_gen", taskBranch: "release", activeBranch: "release", path: "gen/x.go", wantBoth: false},
		{name: "release_explicit_active_out", taskBranch: "release", activeBranch: "release", path: "out/x.go", wantBoth: true},
		{name: "main_empty_active_gen", taskBranch: "main", activeBranch: "", path: "gen/x.go", wantBoth: true},
		{name: "main_empty_active_out", taskBranch: "main", activeBranch: "", path: "out/x.go", wantBoth: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := Snapshot{
				Rev:          10,
				ActiveBranch: tc.activeBranch,
				Repos:        map[string]Repo{"repo": {Path: repo, Branch: "main"}},
				Tasks: []Task{
					{
						ID: "t1", Number: 1, Title: "P1 · first", Kind: "work",
						Repo: "repo", Branch: tc.taskBranch, State: "results_due", Verdict: "approve", Plan: 1,
						Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{tc.path}}},
					},
					{
						ID: "t2", Number: 2, Title: "P1 · second", Kind: "work",
						Repo: "repo", Branch: tc.taskBranch, State: "results_due", Verdict: "approve", Plan: 1,
						Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{tc.path}}},
					},
				},
			}
			snap.LoadRepoDerivedPaths(t.Context())

			report := Build(t.Context(), snap, "", Options{})
			if report.Failure != nil {
				t.Fatalf("Build failure: %v", report.Failure)
			}
			wantCompat := 1
			if tc.wantBoth {
				wantCompat = 2
			}
			if len(report.Compatible) != wantCompat {
				t.Fatalf("Build compatible = %d, want %d (compatible=%+v waiting=%+v)",
					len(report.Compatible), wantCompat, report.Compatible, report.Waiting)
			}
			if !tc.wantBoth {
				if len(report.Waiting) != 1 || len(report.Waiting[0].Reasons) != 1 ||
					report.Waiting[0].Reasons[0].Code != "path_conflict" ||
					!slices.Equal(report.Waiting[0].Reasons[0].Paths, []string{tc.path}) {
					t.Fatalf("expected single path_conflict on %q, got waiting=%+v", tc.path, report.Waiting)
				}
			}

			// Start the first selected candidate and verify post-start admission agrees with Build.
			snap.Tasks[0].Runs = []Run{{ID: 101, Plan: 1, Part: "R1", Holder: "worker-1", Branch: "feat/vrn-1-r1", Root: "/tmp/wt1"}}
			adm, err := Assess(t.Context(), snap, "worker-2", Options{})
			if err != nil {
				t.Fatalf("Assess error: %v", err)
			}
			wantEligible := wantCompat - 1
			if len(adm.Eligible) != wantEligible {
				t.Fatalf("Assess eligible after starting first = %d, want %d (eligible=%+v waiting=%+v)",
					len(adm.Eligible), wantEligible, adm.Eligible, adm.Waiting)
			}
			if !tc.wantBoth {
				if len(adm.Waiting) != 1 || len(adm.Waiting[0].Reasons) != 1 ||
					adm.Waiting[0].Reasons[0].Code != "path_conflict" ||
					!slices.Equal(adm.Waiting[0].Reasons[0].Paths, []string{tc.path}) {
					t.Fatalf("expected post-start path_conflict on %q, got waiting=%+v", tc.path, adm.Waiting)
				}
			}
		})
	}
}

func TestC1MixedBranchesInSameRepoStayConsistentAcrossBuildAndAssess(t *testing.T) {
	t.Parallel()

	makeSnap := func(firstPriority, secondPriority string) Snapshot {
		return Snapshot{
			Rev: 11,
			Repos: map[string]Repo{
				"repo": {Branch: "main"},
			},
			DerivedByRepo: map[string][]string{
				"repo": {"gen/"},
			},
			derivedByBranch: map[pendingTarget][]string{
				{repo: "repo", branch: "main"}:    {"gen/"},
				{repo: "repo", branch: "release"}: {"out/"},
			},
			Tasks: []Task{
				{
					ID: "t1", Number: 1, Priority: firstPriority, Title: "main task", Kind: "work",
					Repo: "repo", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
					Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"gen/x.go"}}},
				},
				{
					ID: "t2", Number: 2, Priority: secondPriority, Title: "release task", Kind: "work",
					Repo: "repo", Branch: "release", State: "results_due", Verdict: "approve", Plan: 1,
					Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{"gen/x.go"}}},
				},
			},
		}
	}

	// Because gen/x.go is derived only on main and NOT on release, Build and Assess must block
	// concurrent execution regardless of which branch starts first.
	for _, tc := range []struct {
		name       string
		p1, p2     string
		startIndex int
	}{
		{name: "main_starts_first", p1: "P0", p2: "P1", startIndex: 0},
		{name: "release_starts_first", p1: "P1", p2: "P0", startIndex: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			snap := makeSnap(tc.p1, tc.p2)
			rep := Build(t.Context(), snap, "", Options{})
			if len(rep.Compatible) != 1 || len(rep.Waiting) != 1 || rep.Waiting[0].Reasons[0].Code != "path_conflict" {
				t.Fatalf("expected 1 compatible and 1 path_conflict waiting, got compat=%+v waiting=%+v", rep.Compatible, rep.Waiting)
			}

			snap.Tasks[tc.startIndex].Runs = []Run{{ID: 201, Plan: 1, Part: "R1", Holder: "worker-1", Branch: "feat/active", Root: "/tmp/wt"}}
			adm, err := Assess(t.Context(), snap, "worker-2", Options{})
			if err != nil {
				t.Fatalf("Assess error: %v", err)
			}
			if len(adm.Eligible) != 0 || len(adm.Waiting) != 1 || adm.Waiting[0].Reasons[0].Code != "path_conflict" {
				t.Fatalf("expected remaining task blocked with path_conflict, got eligible=%+v waiting=%+v", adm.Eligible, adm.Waiting)
			}
		})
	}

	// Uncached branch must not inherit default branch derived rules.
	snap := makeSnap("P1", "P1")
	if got := snap.DerivedPathsFor("repo", "hotfix"); len(got) != 0 {
		t.Fatalf("expected nil derived paths for uncached branch hotfix, got %v", got)
	}
}

func TestC2DerivedPathMatchingPreservesLiteralWhitespace(t *testing.T) {
	t.Parallel()

	rules, err := parseDerivedRules([]byte("derived_paths:\n  - paths: [gen/]\n    regen: buf generate\n"))
	if err != nil {
		t.Fatalf("parseDerivedRules: %v", err)
	}
	if len(rules) != 1 || !slices.Equal(rules[0].Paths, []string{"gen/"}) {
		t.Fatalf("unexpected parsed rules: %+v", rules)
	}
	derived := rules[0].Paths

	// Verify gitcheck.NormalizeScope keeps leading space intact.
	norm, err := gitcheck.NormalizeScope([]string{" gen/x.go"})
	if err != nil || !slices.Equal(norm, []string{" gen/x.go"}) {
		t.Fatalf("NormalizeScope([\" gen/x.go\"]) = %q, err=%v", norm, err)
	}

	cases := []struct {
		name     string
		path     string
		derived  []string
		wantBoth bool
	}{
		{name: "leading_space_dir_does_not_match_gen", path: " gen/x.go", derived: derived, wantBoth: false},
		{name: "leading_space_dir_entry_does_not_match_gen", path: " gen/", derived: derived, wantBoth: false},
		{name: "trailing_space_file_does_not_match_exact", path: "gen/x.go ", derived: []string{"gen/x.go"}, wantBoth: false},
		{name: "control_other_file_conflicts", path: "other.go", derived: derived, wantBoth: false},
		{name: "control_literal_gen_allows_both", path: "gen/x.go", derived: derived, wantBoth: true},
		{name: "literal_leading_space_rule_matches_literal_path", path: " gen/x.go", derived: []string{" gen/"}, wantBoth: true},
		{name: "literal_leading_space_rule_does_not_match_unspaced", path: "gen/x.go", derived: []string{" gen/"}, wantBoth: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			snap := Snapshot{
				Rev: 20,
				Tasks: []Task{
					{
						ID: "t1", Number: 1, Title: "P1 · first", Kind: "work",
						Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
						Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{tc.path}}},
					},
					{
						ID: "t2", Number: 2, Title: "P1 · second", Kind: "work",
						Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
						Parts: []PartSpec{{Key: "R1", State: "missing", Paths: []string{tc.path}}},
					},
				},
			}

			opts := Options{DerivedPaths: tc.derived}
			rep := Build(t.Context(), snap, "", opts)
			if rep.Failure != nil {
				t.Fatalf("Build failure: %v", rep.Failure)
			}
			wantCompat := 1
			if tc.wantBoth {
				wantCompat = 2
			}
			if len(rep.Compatible) != wantCompat {
				t.Fatalf("Build compatible = %d, want %d (compat=%+v waiting=%+v)", len(rep.Compatible), wantCompat, rep.Compatible, rep.Waiting)
			}

			snap.Tasks[0].Runs = []Run{{ID: 301, Plan: 1, Part: "R1", Holder: "w1", Branch: "feat/1", Root: "/tmp/wt1"}}
			adm, err := Assess(t.Context(), snap, "w2", opts)
			if err != nil {
				t.Fatalf("Assess error: %v", err)
			}
			wantEligible := wantCompat - 1
			if len(adm.Eligible) != wantEligible {
				t.Fatalf("Assess eligible = %d, want %d (eligible=%+v waiting=%+v)", len(adm.Eligible), wantEligible, adm.Eligible, adm.Waiting)
			}
		})
	}
}

func criticalTestSnapshot(ref *CriticalRef) Snapshot {
	return Snapshot{
		Rev: 35,
		Tasks: []Task{
			{
				ID: "t1", Number: 1, Title: "P1 · critical gate", Kind: "work",
				Repo: "r", Branch: "main", State: "results_due", Verdict: "approve", Plan: 1,
				Parts: []PartSpec{{
					Key:      "R1",
					State:    "missing",
					Paths:    []string{"pkg/core.go"},
					Critical: ref,
				}},
			},
		},
	}
}

func assertRequestCriticalUnblock(t *testing.T, status string, letter int64) {
	t.Helper()

	rep := Build(t.Context(), criticalTestSnapshot(&CriticalRef{Status: status, Letter: letter}), "", Options{})
	if len(rep.Compatible) != 0 || len(rep.Waiting) != 1 {
		t.Fatalf("expected 1 waiting part, got compat=%+v waiting=%+v", rep.Compatible, rep.Waiting)
	}
	w := rep.Waiting[0]
	if len(w.Reasons) != 1 || w.Reasons[0].Code != "critical_l3" || w.Reasons[0].Next != "request_critical" {
		t.Fatalf("unexpected reasons for %s: %+v", status, w.Reasons)
	}
	if w.Unblock == nil || w.Unblock.Action != "request_critical" || w.Unblock.Target != "VRN-1:R1" {
		t.Fatalf("unexpected unblock for %s: %+v", status, w.Unblock)
	}
	const wantCmdPrefix = "vrn agent critical VRN-1 -rev 35 -part R1"
	if !strings.Contains(w.Unblock.Command, wantCmdPrefix) || !strings.Contains(w.UnblockHint, wantCmdPrefix) {
		t.Fatalf("expected %q in command=%q and hint=%q", wantCmdPrefix, w.Unblock.Command, w.UnblockHint)
	}
	for _, forbidden := range []string{"vrn agent wait", "-letter 42", "msg-42"} {
		if strings.Contains(w.Unblock.Command, forbidden) || strings.Contains(w.UnblockHint, forbidden) || strings.Contains(w.Unblock.Hint, forbidden) {
			t.Fatalf("returned/renew unblock must not contain %q: unblock=%+v hint=%q", forbidden, w.Unblock, w.UnblockHint)
		}
	}
}

func TestC4CriticalL3UnblockActionForReturnedAndRenew(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		status string
		letter int64
	}{
		{name: "returned_with_letter", status: "returned", letter: 42},
		{name: "returned_without_letter", status: "returned", letter: 0},
		{name: "renew_with_letter", status: "renew", letter: 42},
		{name: "renew_without_letter", status: "renew", letter: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRequestCriticalUnblock(t, tc.status, tc.letter)
		})
	}
}

func TestC4CriticalL3PendingUnauthorizedAndApprovedControls(t *testing.T) {
	t.Parallel()

	t.Run("pending_keeps_wait_review_on_letter", func(t *testing.T) {
		t.Parallel()
		rep := Build(t.Context(), criticalTestSnapshot(&CriticalRef{Status: "pending", Letter: 42}), "", Options{})
		if len(rep.Compatible) != 0 || len(rep.Waiting) != 1 {
			t.Fatalf("expected 1 waiting part, got compat=%+v waiting=%+v", rep.Compatible, rep.Waiting)
		}
		w := rep.Waiting[0]
		if len(w.Reasons) != 1 || w.Reasons[0].Code != "critical_l3" || w.Reasons[0].Next != "wait_critical" {
			t.Fatalf("unexpected reasons: %+v", w.Reasons)
		}
		if w.Unblock == nil || w.Unblock.Action != "wait_review" || w.Unblock.Target != "msg-42" ||
			w.Unblock.Command != "vrn agent wait -letter 42 -timeout 2m" {
			t.Fatalf("unexpected pending unblock: %+v", w.Unblock)
		}
		if !strings.Contains(w.UnblockHint, "vrn agent wait -letter 42 -timeout 2m") {
			t.Fatalf("expected wait command in pending hint, got %q", w.UnblockHint)
		}
	})

	t.Run("unauthorized_does_not_wait_on_old_letter", func(t *testing.T) {
		t.Parallel()
		rep := Build(t.Context(), criticalTestSnapshot(&CriticalRef{Status: "unauthorized", Letter: 42}), "", Options{})
		if len(rep.Waiting) != 1 || rep.Waiting[0].Unblock == nil {
			t.Fatalf("expected 1 waiting part with unblock, got %+v", rep.Waiting)
		}
		w := rep.Waiting[0]
		if w.Unblock.Action != "check_authority" || w.Unblock.Target != "VRN-1:R1" {
			t.Fatalf("unexpected unauthorized unblock: %+v", w.Unblock)
		}
		if strings.Contains(w.Unblock.Command, "vrn agent wait") || strings.Contains(w.UnblockHint, "vrn agent wait") {
			t.Fatalf("unauthorized must not suggest waiting on old letter: %+v %q", w.Unblock, w.UnblockHint)
		}
	})

	t.Run("approved_control_is_compatible", func(t *testing.T) {
		t.Parallel()
		rep := Build(t.Context(), criticalTestSnapshot(&CriticalRef{Status: "approved", Letter: 42}), "", Options{})
		if len(rep.Compatible) != 1 || len(rep.Waiting) != 0 {
			t.Fatalf("expected approved critical part compatible, got compat=%+v waiting=%+v", rep.Compatible, rep.Waiting)
		}
	})
}
