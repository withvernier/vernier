package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

func TestAnnotateReadyPlanValidatesFastForwardSuiteAndBatchCompat(t *testing.T) {
	f, _ := newIsolatedMergeFixture(t)
	repo := f.app.repos[f.app.project]
	base := f.git("rev-parse", "main")

	// 1. FF branch editing Go code without VRN_MERGE_CHECKS must NOT get canMerge/batchCompatible.
	_, goSHA := acceptRegularCommitOnWorktree(t, f, "FF Go change", "feat/ff-go", "pkg/app.go", "package pkg\n\nfunc V() int { return 1 }\n", base)
	// 2. FF branch editing docs-only .md must remain ready even without VRN_MERGE_CHECKS.
	_, docsSHA := acceptRegularCommitOnWorktree(t, f, "FF docs change", "feat/ff-docs", "docs/notes.md", "notes\n", base)

	t.Setenv("VRN_MERGE_CHECKS", "")
	if err := os.Unsetenv("VRN_MERGE_CHECKS"); err != nil {
		t.Fatal(err)
	}
	plans := readPlans(t, f)
	goPlan := findPlanBySHA(t, plans, goSHA)
	if goPlan.MergeMode != gitcheck.MergeModeFastForward {
		t.Fatalf("expected fast_forward mode for go branch, got %+v", goPlan)
	}
	if goPlan.CanMerge || goPlan.BatchCompatible || !strings.Contains(goPlan.MergeBlocked, "VRN_MERGE_CHECKS") {
		t.Fatalf("expected FF Go branch blocked without VRN_MERGE_CHECKS, got %+v", goPlan)
	}
	docsPlan := findPlanBySHA(t, plans, docsSHA)
	if docsPlan.MergeMode != gitcheck.MergeModeFastForward || !docsPlan.CanMerge || docsPlan.MergeBlocked != "" {
		t.Fatalf("expected FF docs-only branch ready without VRN_MERGE_CHECKS, got %+v", docsPlan)
	}

	// 3. Configuring VRN_MERGE_CHECKS marks the FF Go branch ready without running the command in preview.
	marker := filepath.Join(t.TempDir(), "should-not-run-on-preview")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"touch '`+marker+`'"}`)
	plans = readPlans(t, f)
	goPlan = findPlanBySHA(t, plans, goSHA)
	if !goPlan.CanMerge || goPlan.MergeBlocked != "" || !goPlan.BatchCompatible {
		t.Fatalf("expected FF Go branch ready with configured checks, got %+v", goPlan)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("preview must not execute merge check command")
	}

	// 4. FF branch touching protected holdout path must be blocked in preview and excluded from batch compatibility.
	_, holdoutSHA := acceptRegularCommitOnWorktree(t, f, "FF holdout tamper", "feat/ff-holdout", "tests/holdout/secret_test.go", "package holdout\n", base)
	t.Setenv("VRN_MERGE_CHECKS", `{
		"*": "true",
		"holdout": {"command": "true", "holdout": true, "protected_paths": ["tests/holdout/"]}
	}`)
	plans = readPlans(t, f)
	holdoutPlan := findPlanBySHA(t, plans, holdoutSHA)
	if holdoutPlan.MergeMode != gitcheck.MergeModeFastForward {
		t.Fatalf("expected fast_forward mode for holdout branch, got %+v", holdoutPlan)
	}
	if holdoutPlan.CanMerge || holdoutPlan.BatchCompatible || !strings.Contains(holdoutPlan.MergeBlocked, "holdout/canary") {
		t.Fatalf("expected FF holdout violation blocked in preview, got %+v", holdoutPlan)
	}
	if head := f.git("rev-parse", "main"); head != base || repo.Key == "" {
		t.Fatalf("preview must not move main: %s != %s", head, base)
	}
}

func TestPairAutoMergeEnforcesDerivedArtifactRules(t *testing.T) {
	t.Run("verify_only_blocks_drift", func(t *testing.T) {
		f, policyDir := newIsolatedMergeFixture(t)
		repo := f.app.repos[f.app.project]
		writeDerivedPolicy(t, policyDir, repo.Key, "true", []merge.DerivedArtifactRule{
			{
				Triggers:   []string{"src/"},
				Outputs:    []string{"dist/"},
				Command:    "mkdir -p dist && cat src/app.txt > dist/out.txt",
				VerifyOnly: true,
			},
		})

		sDrift, wtDrift := startPairRangeSession(t, f, "Pair verify_only drift", []string{"src/"}, "pair/derived-drift")
		baseBefore := f.git("rev-parse", "main")
		driftSHA := commitFileInWorktree(t, wtDrift, "src/app.txt", "v1\n", "update src without dist")
		finDrift, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
			RunID: sDrift.RunID, SHA: driftSHA, Summary: "Drift", ChecksPassed: true, AutoMerge: true,
		})
		if err != nil || finDrift.Status != "accepted" {
			t.Fatalf("pair finish drift: %+v, %v", finDrift, err)
		}
		if finDrift.Merged || finDrift.ReadyToMerge || !strings.Contains(finDrift.MergeError, "verify_only") {
			t.Fatalf("expected verify_only error blocking pair auto-merge, got %+v", finDrift)
		}
		if head := f.git("rev-parse", "main"); head != baseBefore {
			t.Fatalf("main moved on verify_only drift: %s != %s", head, baseBefore)
		}
	})

	t.Run("verify_only_allows_match", func(t *testing.T) {
		f, policyDir := newIsolatedMergeFixture(t)
		repo := f.app.repos[f.app.project]
		writeDerivedPolicy(t, policyDir, repo.Key, "true", []merge.DerivedArtifactRule{
			{
				Triggers:   []string{"src/"},
				Outputs:    []string{"dist/"},
				Command:    "mkdir -p dist && cat src/app.txt > dist/out.txt",
				VerifyOnly: true,
			},
		})

		sMatch, wtMatch := startPairRangeSession(t, f, "Pair verify_only match", []string{"src/", "dist/"}, "pair/derived-match")
		commitFileInWorktree(t, wtMatch, "src/app.txt", "v2\n", "update src")
		matchSHA := commitFileInWorktree(t, wtMatch, "dist/out.txt", "v2\n", "update dist")
		finMatch, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
			RunID: sMatch.RunID, SHA: matchSHA, Summary: "Match", ChecksPassed: true, AutoMerge: true,
		})
		if err != nil || finMatch.Status != "accepted" {
			t.Fatalf("pair finish match: %+v, %v", finMatch, err)
		}
		if !finMatch.Merged || finMatch.MergeKind != "pair" || finMatch.MergeError != "" {
			t.Fatalf("expected matching verify_only pair auto-merge to succeed, got %+v", finMatch)
		}
		if head := f.git("rev-parse", "main"); head != matchSHA {
			t.Fatalf("main = %s, want %s", head, matchSHA)
		}
	})

	t.Run("materializing_rule_blocks_stale_ff_automerge", func(t *testing.T) {
		f, policyDir := newIsolatedMergeFixture(t)
		repo := f.app.repos[f.app.project]
		writeDerivedPolicy(t, policyDir, repo.Key, "true", []merge.DerivedArtifactRule{
			{
				Triggers: []string{"src/"},
				Outputs:  []string{"dist/"},
				Command:  "mkdir -p dist && cat src/app.txt > dist/bundle.txt",
			},
		})

		sStale, wtStale := startPairRangeSession(t, f, "Pair stale derived", []string{"src/"}, "pair/derived-stale")
		baseBefore := f.git("rev-parse", "main")
		staleSHA := commitFileInWorktree(t, wtStale, "src/app.txt", "fresh\n", "update src only")
		finStale, err := f.app.transactions().PairFinish(t.Context(), transaction.PairFinishRequest{
			RunID: sStale.RunID, SHA: staleSHA, Summary: "Stale derived", ChecksPassed: true, AutoMerge: true,
		})
		if err != nil || finStale.Status != "accepted" {
			t.Fatalf("pair finish stale: %+v, %v", finStale, err)
		}
		if finStale.Merged || finStale.ReadyToMerge || !strings.Contains(finStale.MergeError, "Смене") || strings.Contains(finStale.MergeError, "Почт") {
			t.Fatalf("expected stale derived_artifacts to defer pair auto-merge to Shift without Mail lexicon, got %+v", finStale)
		}
		if head := f.git("rev-parse", "main"); head != baseBefore {
			t.Fatalf("main moved on stale derived_artifacts: %s != %s", head, baseBefore)
		}
	})
}
