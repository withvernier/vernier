package merge

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func setupHoldout3WayFixture(t *testing.T) (gitcheck.Repository, string, map[string]gitcheck.Integration) {
	t.Helper()
	repo, runGit, commitFile := initSuiteGitRepo(t)
	commitFile("tests/holdout/auth_test.go", "package holdout\nconst Version = 1\n")
	commitFile("tests/canary/v1/api_test.go", "package canary\nconst Version = 1\n")
	baseMain := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/clean-3way", baseMain)
	cleanSHA := commitFile("internal/app/feature.go", "package app\nconst Feature = true\n")

	runGit("switch", "-c", "feat/clean-docs", baseMain)
	docsSHA := commitFile("docs/notes.md", "notes\n")

	runGit("switch", "-c", "feat/tamper-holdout", baseMain)
	tamperHoldoutSHA := commitFile("tests/holdout/auth_test.go", "package holdout\nconst Version = 999\n")

	runGit("switch", "-c", "feat/tamper-same-content", baseMain)
	commitFile("internal/app/same_content.go", "package app\nconst Same = true\n")
	tamperSameSHA := commitFile("tests/holdout/auth_test.go", "package holdout\nconst Version = 2\n")

	runGit("switch", "-c", "feat/tamper-canary", baseMain)
	tamperCanarySHA := commitFile("tests/canary/v1/api_test.go", "package canary\nconst Version = 999\n")

	// Legitimately advance main by updating files inside ProtectedPaths after feature branches forked.
	runGit("switch", "main")
	commitFile("tests/holdout/auth_test.go", "package holdout\nconst Version = 2\n")
	newMain := commitFile("tests/canary/v1/api_test.go", "package canary\nconst Version = 2\n")

	runGit("switch", "-c", "feat/clean-synced", cleanSHA)
	runGit("merge", "--no-edit", newMain)
	syncedSHA := runGit("rev-parse", "HEAD")

	plans := map[string]gitcheck.Integration{
		"clean":         {TargetHead: newMain, SHA: cleanSHA, Commits: []string{cleanSHA}},
		"docs":          {TargetHead: newMain, SHA: docsSHA, Commits: []string{docsSHA}},
		"synced":        {TargetHead: newMain, SHA: cleanSHA, SyncHead: syncedSHA, Commits: []string{cleanSHA}},
		"tamperHoldout": {TargetHead: newMain, SHA: tamperHoldoutSHA, Commits: []string{tamperHoldoutSHA}},
		"tamperSame":    {TargetHead: newMain, SHA: tamperSameSHA, Commits: []string{tamperSameSHA}},
		"tamperCanary":  {TargetHead: newMain, SHA: tamperCanarySHA, Commits: []string{tamperCanarySHA}},
	}
	return repo, newMain, plans
}

func TestHoldout3WayProtectedPathsUseMergeBase(t *testing.T) {
	repo, newMain, plans := setupHoldout3WayFixture(t)

	t.Setenv("VRN_MERGE_CHECKS", `{
		"*": "echo base",
		"web": {"command": "echo web", "paths": ["web/"]},
		"holdout-auth": {
			"command": "echo holdout-auth",
			"holdout": true,
			"protected_paths": ["tests/holdout/"]
		},
		"canary-api": {
			"command": "echo canary-api",
			"paths": ["internal/api/"],
			"canary": true,
			"protected_paths": ["tests/canary/**/*.go"]
		}
	}`)

	t.Run("clean_3way_branch_passes_after_main_updates_protected_paths", func(t *testing.T) {
		suite, err := buildTestSuite(t, repo, newMain, []gitcheck.Integration{plans["clean"]}, json.RawMessage(`{}`), false)
		if err != nil {
			t.Fatalf("clean 3-way branch falsely blocked after main updated ProtectedPaths: %v", err)
		}
		if !slices.Equal(suite.Scenarios, []string{"git diff --check", "*", "canary-api", "holdout-auth"}) ||
			!slices.Equal(suite.SkippedByPaths, []string{"web"}) {
			t.Fatalf("unexpected clean 3-way suite: %+v", suite)
		}
	})

	t.Run("clean_3way_batch_passes_after_main_updates_protected_paths", func(t *testing.T) {
		suite, err := buildTestSuite(t, repo, newMain, []gitcheck.Integration{plans["clean"], plans["docs"]}, json.RawMessage(`{}`), true)
		if err != nil {
			t.Fatalf("clean 3-way batch falsely blocked after main updated ProtectedPaths: %v", err)
		}
		if !slices.Equal(suite.Scenarios, []string{"git diff --check", "*", "canary-api", "holdout-auth"}) ||
			!slices.Equal(suite.SkippedByPaths, []string{"web"}) {
			t.Fatalf("unexpected clean 3-way batch suite: %+v", suite)
		}
	})

	t.Run("clean_synced_branch_passes", func(t *testing.T) {
		suite, err := buildTestSuite(t, repo, newMain, []gitcheck.Integration{plans["synced"]}, json.RawMessage(`{}`), false)
		if err != nil {
			t.Fatalf("clean synced branch falsely blocked: %v", err)
		}
		if !slices.Equal(suite.Scenarios, []string{"git diff --check", "*", "canary-api", "holdout-auth"}) {
			t.Fatalf("unexpected synced suite: %+v", suite)
		}
	})

	t.Run("tampering_3way_branch_blocked_fail_closed", func(t *testing.T) {
		_, err := buildTestSuite(t, repo, newMain, []gitcheck.Integration{plans["tamperHoldout"]}, json.RawMessage(`{}`), false)
		if err == nil || !strings.Contains(err.Error(), "tests/holdout/auth_test.go") || !strings.Contains(err.Error(), "holdout-auth") {
			t.Fatalf("expected holdout tamper rejection, got: %v", err)
		}
	})

	t.Run("tampering_3way_branch_matching_main_content_still_blocked_fail_closed", func(t *testing.T) {
		_, err := buildTestSuite(t, repo, newMain, []gitcheck.Integration{plans["tamperSame"]}, json.RawMessage(`{}`), false)
		if err == nil || !strings.Contains(err.Error(), "tests/holdout/auth_test.go") || !strings.Contains(err.Error(), "holdout-auth") {
			t.Fatalf("expected same-content holdout tamper rejection, got: %v", err)
		}
	})

	t.Run("tampering_3way_batch_blocked_fail_closed", func(t *testing.T) {
		_, err := buildTestSuite(t, repo, newMain, []gitcheck.Integration{plans["clean"], plans["tamperCanary"]}, json.RawMessage(`{}`), true)
		if err == nil || !strings.Contains(err.Error(), "tests/canary/v1/api_test.go") || !strings.Contains(err.Error(), "canary-api") {
			t.Fatalf("expected batch canary tamper rejection, got: %v", err)
		}
	})
}

func TestHoldout3WayCollectChangedPathsFallbackWithoutMergeBase(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	mainHead := runGit("rev-parse", "main")

	// Orphan branch has no merge-base with main; collectChangedPaths must fall back to targetHead..tip fail-closed.
	runGit("switch", "--orphan", "feat/orphan")
	runGit("rm", "-rf", "--ignore-unmatch", ".")
	orphanSHA := commitFile("tests/holdout/orphan_test.go", "package holdout\n")

	t.Setenv("VRN_MERGE_CHECKS", `{
		"*": "echo base",
		"holdout-auth": {
			"command": "echo holdout-auth",
			"holdout": true,
			"protected_paths": ["tests/holdout/"]
		}
	}`)

	orphanPlan := gitcheck.Integration{TargetHead: mainHead, SHA: orphanSHA, Commits: []string{orphanSHA}}
	_, err := buildTestSuite(t, repo, mainHead, []gitcheck.Integration{orphanPlan}, json.RawMessage(`{}`), false)
	if err == nil || !strings.Contains(err.Error(), "tests/holdout/orphan_test.go") {
		t.Fatalf("expected orphan branch touching ProtectedPaths to fail closed, got: %v", err)
	}
}
