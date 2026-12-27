package merge

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func makeRealEvalProof(t *testing.T, repo gitcheck.Repository, commit, scenario, cmd string) (VerifiedScenarioProof, eval.Report) {
	t.Helper()
	report, err := eval.Evaluate(t.Context(), eval.Request{
		RepoDir:  repo.Path,
		Ref:      commit,
		Commands: []string{cmd},
	})
	if err != nil || !report.Passed || report.DirtyAfterEval {
		t.Fatalf("eval.Evaluate(%q) failed: report=%+v err=%v", cmd, report, err)
	}
	return VerifiedScenarioProof{
		Scenario:       scenario,
		Command:        cmd,
		Status:         openspec.EvidencePassed,
		CommitSHA:      report.CommitSHA,
		TreeSHA:        report.TreeSHA,
		EvidenceSHA256: report.EvidenceSHA256,
		Dirty:          report.DirtyAfterEval,
		AcceptVerified: true,
		Report:         eval.FormatEvalScenarioReport(report),
	}, report
}

func makeSnapshotWithEvidence(t *testing.T, repoKey, commit string, evidence ...openspec.ScenarioEvidence) json.RawMessage {
	t.Helper()
	required := make([]string, 0, len(evidence))
	for _, ev := range evidence {
		required = append(required, ev.Scenario)
	}
	payload := map[string]any{
		"tasks": []map[string]any{
			{
				"parts": []map[string]any{
					{
						"key":             "R1",
						"state":           "accepted",
						"request":         101,
						"commits":         map[string]string{repoKey: commit},
						"required_checks": required,
					},
				},
				"history": []map[string]any{
					{
						"id":       101,
						"key":      "R1",
						"decision": "approve",
						"commits":  map[string]string{repoKey: commit},
						"evidence": evidence,
					},
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestVerifiedTreeFastPath(t *testing.T) {
	if integrationProofCacheCap < 64 {
		t.Fatalf("integrationProofCacheCap = %d, want >= 64", integrationProofCacheCap)
	}
	if integrationProofCacheTTL < 15*time.Minute {
		t.Fatalf("integrationProofCacheTTL = %v, want >= 15m", integrationProofCacheTTL)
	}
	t.Run("helper_can_reuse_verified_evidence_fail_closed", testCanReuseVerifiedEvidenceFailClosed)
	t.Run("exact_ff_tree_reuses_proof_without_invoking_evaluator", testExactFFTreeReusesProof)
	t.Run("different_tree_3way_merge_always_reruns_evaluator", testDifferentTree3WayAlwaysReruns)
	t.Run("dirty_or_missing_evidence_sha256_always_reruns_evaluator", testDirtyOrMissingEvidenceAlwaysReruns)
	t.Run("policy_blob_change_invalidates_verified_fastpath", testPolicyBlobChangeInvalidatesFastPath)
	t.Run("holdout_canary_diff_check_and_migrations_always_run_on_exact_ff", testAlwaysRunAndDiffAndMigrations)
	t.Run("proof_cache_enlarged_cap_and_ttl", testProofCacheEnlargedCapAndTTL)
}

func testCanReuseVerifiedEvidenceFailClosed(t *testing.T) {
	tree := strings.Repeat("a", 40)
	otherTree := strings.Repeat("b", 40)
	validDigest := strings.Repeat("c", 64)
	const cmd = "go test ./internal/desk/merge"

	good := VerifiedScenarioProof{
		Scenario:       "unit",
		Command:        cmd,
		Status:         openspec.EvidencePassed,
		TreeSHA:        tree,
		EvidenceSHA256: validDigest,
		Dirty:          false,
	}
	if !CanReuseVerifiedEvidence(tree, cmd, []VerifiedScenarioProof{good}) {
		t.Fatal("expected exact matching clean proof to be reusable")
	}

	acceptSc := VerifiedScenarioProof{
		Scenario:       cmd,
		Status:         openspec.EvidencePassed,
		TreeSHA:        tree,
		EvidenceSHA256: validDigest,
		Dirty:          false,
		AcceptVerified: true,
	}
	if !CanReuseVerifiedEvidence(tree, cmd, []VerifiedScenarioProof{acceptSc}) {
		t.Fatal("expected AcceptVerified scenario matching cmd to be reusable")
	}

	fullDiffCmd := "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + otherTree + " HEAD --"
	rejectCases := []struct {
		name string
		tree string
		cmd  string
		ev   VerifiedScenarioProof
	}{
		{"different_tree", otherTree, cmd, good},
		{"empty_tree", "", cmd, good},
		{"invalid_tree", "not-a-sha", cmd, good},
		{"dirty_true", tree, cmd, func() VerifiedScenarioProof { e := good; e.Dirty = true; return e }()},
		{"missing_evidence_sha256", tree, cmd, func() VerifiedScenarioProof { e := good; e.EvidenceSHA256 = ""; return e }()},
		{"invalid_evidence_sha256", tree, cmd, func() VerifiedScenarioProof { e := good; e.EvidenceSHA256 = "short"; return e }()},
		{"status_failed", tree, cmd, func() VerifiedScenarioProof { e := good; e.Status = openspec.EvidenceFailed; return e }()},
		{"different_command", tree, "go test ./...", good},
		{"git_diff_check_plain", tree, "git diff --check", func() VerifiedScenarioProof { e := good; e.Command = "git diff --check"; return e }()},
		{"git_diff_check_full", tree, fullDiffCmd, func() VerifiedScenarioProof { e := good; e.Command = fullDiffCmd; return e }()},
		{"scenario_without_accept_verified", tree, cmd, func() VerifiedScenarioProof { e := acceptSc; e.AcceptVerified = false; return e }()},
	}
	for _, tc := range rejectCases {
		if CanReuseVerifiedEvidence(tc.tree, tc.cmd, []VerifiedScenarioProof{tc.ev}) {
			t.Errorf("%s: expected CanReuseVerifiedEvidence=false", tc.name)
		}
	}
}

func testExactFFTreeReusesProof(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	base := runGit("rev-parse", "main")
	runGit("switch", "-c", "feat/ff-reuse", base)
	candSHA := commitFile("pkg/app.go", "package pkg\nconst Ready = true\n")
	candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")

	evalLog := filepath.Join(t.TempDir(), "ff-reuse.log")
	t.Setenv("VRN_TEST_FF_REUSE_LOG", evalLog)
	cmd := `echo ran >> "$VRN_TEST_FF_REUSE_LOG"`

	proofEv, _ := makeRealEvalProof(t, repo, candSHA, "unit", cmd)
	if got := countLines(evalLog); got != 1 {
		t.Fatalf("setup eval expected 1 run, got %d", got)
	}

	suite := Suite{
		ID:               "ff-reuse-exact-" + candSHA,
		Commands:         []string{cmd},
		Scenarios:        []string{"unit"},
		SubmittedTreeSHA: candTree,
		VerifiedEvidence: []VerifiedScenarioProof{proofEv},
	}
	got, err := suite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: candSHA}, gitcheck.IntegrationProof{})
	if err != nil {
		t.Fatalf("FastForwardProof failed: %v", err)
	}
	if !suite.Confirms(got, candTree) {
		t.Fatalf("proof does not confirm tree %s: %+v", candTree, got)
	}
	if runs := countLines(evalLog); runs != 1 {
		t.Fatalf("expected verified-tree fast path to skip evaluator (1 setup run), got %d runs", runs)
	}
}

func testDifferentTree3WayAlwaysReruns(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	base := runGit("rev-parse", "main")
	runGit("switch", "-c", "feat/3way", base)
	candSHA := commitFile("pkg/feat.go", "package pkg\nconst Feat = 1\n")
	candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")

	evalLog := filepath.Join(t.TempDir(), "3way.log")
	t.Setenv("VRN_TEST_3WAY_LOG", evalLog)
	cmd := `echo ran >> "$VRN_TEST_3WAY_LOG"`

	proofEv, _ := makeRealEvalProof(t, repo, candSHA, "unit", cmd)
	if got := countLines(evalLog); got != 1 {
		t.Fatalf("setup eval expected 1 run, got %d", got)
	}

	runGit("switch", "main")
	commitFile("pkg/main_only.go", "package pkg\nconst Main = 2\n")
	runGit("merge", "--no-edit", "feat/3way")
	mergedSHA := runGit("rev-parse", "HEAD")
	mergedTree := runGit("rev-parse", "--verify", mergedSHA+"^{tree}")
	if mergedTree == candTree {
		t.Fatal("expected 3-way merge to produce distinct tree_sha")
	}

	suite := Suite{
		ID:               "ff-3way-mismatch-" + mergedSHA,
		Commands:         []string{cmd},
		Scenarios:        []string{"unit"},
		SubmittedTreeSHA: candTree,
		VerifiedEvidence: []VerifiedScenarioProof{proofEv},
	}
	got, err := suite.Run(repo)(t.Context(), mergedSHA)
	if err != nil || !suite.Confirms(got, mergedTree) {
		t.Fatalf("3-way Suite.Run failed: proof=%+v err=%v", got, err)
	}
	if runs := countLines(evalLog); runs != 2 {
		t.Fatalf("expected 3-way merge with new tree_sha to re-run evaluator (2 runs), got %d", runs)
	}
}

func testDirtyOrMissingEvidenceAlwaysReruns(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	base := runGit("rev-parse", "main")
	runGit("switch", "-c", "feat/dirty-check", base)
	candSHA := commitFile("pkg/dirty.go", "package pkg\nconst Clean = true\n")
	candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")

	evalLog := filepath.Join(t.TempDir(), "dirty-missing.log")
	t.Setenv("VRN_TEST_DIRTY_MISSING_LOG", evalLog)
	cmd := `echo ran >> "$VRN_TEST_DIRTY_MISSING_LOG"`
	proofEv, _ := makeRealEvalProof(t, repo, candSHA, "unit", cmd)

	dirtyEv := proofEv
	dirtyEv.Dirty = true
	dirtySuite := Suite{
		ID:               "ff-dirty-" + candSHA,
		Commands:         []string{cmd},
		Scenarios:        []string{"unit"},
		SubmittedTreeSHA: candTree,
		VerifiedEvidence: []VerifiedScenarioProof{dirtyEv},
	}
	if _, err := dirtySuite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: candSHA}, gitcheck.IntegrationProof{}); err != nil {
		t.Fatalf("dirty fallback failed: %v", err)
	}
	if runs := countLines(evalLog); runs != 2 {
		t.Fatalf("expected dirty=true evidence to re-run evaluator (2 runs), got %d", runs)
	}

	noDigestEv := proofEv
	noDigestEv.EvidenceSHA256 = ""
	noDigestSuite := Suite{
		ID:               "ff-nodigest-" + candSHA,
		Commands:         []string{cmd},
		Scenarios:        []string{"unit"},
		SubmittedTreeSHA: candTree,
		VerifiedEvidence: []VerifiedScenarioProof{noDigestEv},
	}
	if _, err := noDigestSuite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: candSHA}, gitcheck.IntegrationProof{}); err != nil {
		t.Fatalf("missing digest fallback failed: %v", err)
	}
	if runs := countLines(evalLog); runs != 3 {
		t.Fatalf("expected missing evidence_sha256 to re-run evaluator (3 runs), got %d", runs)
	}
}

func testPolicyBlobChangeInvalidatesFastPath(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	commitFile(".vernier/policy.yaml", "worktree:\n  bootstrap_cmd: none\n")
	base := runGit("rev-parse", "main")
	runGit("switch", "-c", "feat/policy-bind", base)
	candSHA := commitFile("pkg/policy.go", "package pkg\n")
	candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")

	evalLog := filepath.Join(t.TempDir(), "policy-bind.log")
	t.Setenv("VRN_TEST_POLICY_BIND_LOG", evalLog)
	cmd := `echo ran >> "$VRN_TEST_POLICY_BIND_LOG"`
	proofEv, _ := makeRealEvalProof(t, repo, candSHA, "unit", cmd)

	runGit("switch", "main")
	newMain := commitFile(".vernier/policy.yaml", "# changed\nworktree:\n  bootstrap_cmd: none\n")

	suite := Suite{
		ID:               "ff-policy-changed-" + candSHA,
		Commands:         []string{cmd},
		Scenarios:        []string{"unit"},
		SubmittedTreeSHA: candTree,
		VerifiedEvidence: []VerifiedScenarioProof{proofEv},
	}
	if _, err := suite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: newMain, SHA: candSHA}, gitcheck.IntegrationProof{}); err != nil {
		t.Fatalf("policy-changed run failed: %v", err)
	}
	if runs := countLines(evalLog); runs != 2 {
		t.Fatalf("expected policy_blob mismatch to re-run evaluator (2 runs), got %d", runs)
	}
}

func testAlwaysRunAndDiffAndMigrations(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	commitFile(".vernier/migration-dirs", "migrations\n")
	commitFile("migrations/001_init.sql", "SELECT 1;\n")
	base := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/ff-always-run", base)
	candSHA := commitFile("pkg/work.go", "package pkg\nconst Work = true\n")
	candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")

	tmp := t.TempDir()
	projectLog := filepath.Join(tmp, "project.log")
	holdoutLog := filepath.Join(tmp, "holdout.log")
	canaryLog := filepath.Join(tmp, "canary.log")
	t.Setenv("VRN_TEST_FF_PROJ_LOG", projectLog)
	t.Setenv("VRN_TEST_FF_HOLD_LOG", holdoutLog)
	t.Setenv("VRN_TEST_FF_CAN_LOG", canaryLog)

	projCmd := `echo proj >> "$VRN_TEST_FF_PROJ_LOG"`
	holdCmd := `echo hold >> "$VRN_TEST_FF_HOLD_LOG"`
	canCmd := `echo can >> "$VRN_TEST_FF_CAN_LOG"`

	_, projReport := makeRealEvalProof(t, repo, candSHA, "unit", projCmd)
	_, holdReport := makeRealEvalProof(t, repo, candSHA, "holdout-auth", holdCmd)
	_, canReport := makeRealEvalProof(t, repo, candSHA, "canary-api", canCmd)

	policyJSON, err := json.Marshal(map[string]any{
		"*":            map[string]any{"command": projCmd, "accept_verified_scenarios": true},
		"holdout-auth": map[string]any{"command": holdCmd, "holdout": true},
		"canary-api":   map[string]any{"command": canCmd, "canary": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", string(policyJSON))

	// Even when snapshot supplies verified evidence for project, holdout, and canary,
	// ONLY project is reused; holdout, canary, and git diff --check ALWAYS run!
	data := makeSnapshotWithEvidence(t, repo.Key, candSHA,
		openspec.ScenarioEvidence{Scenario: "unit", Required: true, Test: projCmd, Status: openspec.EvidencePassed, SHA: candSHA, TreeSHA: candTree, Report: eval.FormatEvalScenarioReport(projReport)},
		openspec.ScenarioEvidence{Scenario: "holdout-auth", Required: true, Test: holdCmd, Status: openspec.EvidencePassed, SHA: candSHA, TreeSHA: candTree, Report: eval.FormatEvalScenarioReport(holdReport)},
		openspec.ScenarioEvidence{Scenario: "canary-api", Required: true, Test: canCmd, Status: openspec.EvidencePassed, SHA: candSHA, TreeSHA: candTree, Report: eval.FormatEvalScenarioReport(canReport)},
	)
	plan := gitcheck.Integration{TargetHead: base, SHA: candSHA, Commits: []string{candSHA}, MergeMode: gitcheck.MergeModeFastForward}
	suite, err := IntegrationSuite(t.Context(), repo, base, []gitcheck.Integration{plan}, data, false)
	if err != nil {
		t.Fatalf("IntegrationSuite failed: %v", err)
	}
	got, err := suite.FastForwardProof(t.Context(), repo, plan, gitcheck.IntegrationProof{})
	if err != nil || !suite.Confirms(got, candTree) {
		t.Fatalf("FastForwardProof failed: proof=%+v err=%v", got, err)
	}
	if runs := countLines(projectLog); runs != 1 {
		t.Fatalf("expected project command to be reused (1 setup run), got %d", runs)
	}
	if runs := countLines(holdoutLog); runs != 2 {
		t.Fatalf("expected holdout check to ALWAYS re-run on FF (1 setup + 1 merge = 2), got %d", runs)
	}
	if runs := countLines(canaryLog); runs != 2 {
		t.Fatalf("expected canary check to ALWAYS re-run on FF (1 setup + 1 merge = 2), got %d", runs)
	}

	// Trailing whitespace must STILL fail git diff --check even when projCmd has valid evidence.
	runGit("switch", "-c", "feat/ff-ws", base)
	wsSHA := commitFile("pkg/ws.go", "package pkg   \n")
	wsTree := runGit("rev-parse", "--verify", wsSHA+"^{tree}")
	_, wsReport := makeRealEvalProof(t, repo, wsSHA, "unit", projCmd)
	wsData := makeSnapshotWithEvidence(t, repo.Key, wsSHA,
		openspec.ScenarioEvidence{Scenario: "unit", Required: true, Test: projCmd, Status: openspec.EvidencePassed, SHA: wsSHA, TreeSHA: wsTree, Report: eval.FormatEvalScenarioReport(wsReport)},
	)
	wsPlan := gitcheck.Integration{TargetHead: base, SHA: wsSHA, Commits: []string{wsSHA}, MergeMode: gitcheck.MergeModeFastForward}
	wsSuite, err := IntegrationSuite(t.Context(), repo, base, []gitcheck.Integration{wsPlan}, wsData, false)
	if err != nil {
		t.Fatalf("ws IntegrationSuite failed: %v", err)
	}
	if _, err := wsSuite.FastForwardProof(t.Context(), repo, wsPlan, gitcheck.IntegrationProof{}); err == nil {
		t.Fatal("expected git diff --check to catch trailing whitespace even with valid verified evidence")
	}

	// Duplicate migration version must STILL fail even when all commands have valid evidence.
	runGit("switch", "-c", "feat/ff-dup-mig", base)
	dupSHA := commitFile("migrations/001_dup.sql", "SELECT 2;\n")
	dupTree := runGit("rev-parse", "--verify", dupSHA+"^{tree}")
	dupProof, _ := makeRealEvalProof(t, repo, dupSHA, "unit", projCmd)
	dupSuite := Suite{
		ID:               "ff-dup-mig-" + dupSHA,
		Commands:         []string{projCmd},
		Scenarios:        []string{"unit"},
		SubmittedTreeSHA: dupTree,
		VerifiedEvidence: []VerifiedScenarioProof{dupProof},
	}
	if _, err := dupSuite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: dupSHA}, gitcheck.IntegrationProof{}); err == nil {
		t.Fatal("expected migration version guard to reject duplicate migration even with verified evidence")
	}
}

func testProofCacheEnlargedCapAndTTL(t *testing.T) {
	if integrationProofCacheCap < 64 {
		t.Fatalf("integrationProofCacheCap = %d, want >= 64", integrationProofCacheCap)
	}
	if integrationProofCacheTTL < 15*time.Minute {
		t.Fatalf("integrationProofCacheTTL = %v, want >= 15m", integrationProofCacheTTL)
	}
	repo := gitcheck.Repository{Key: "app", Path: t.TempDir(), Branch: "main"}
	key := integrationProofKey{
		repo:          repo,
		tree:          strings.Repeat("d", 40),
		checks:        "suite-cache-key",
		policyBlob:    strings.Repeat("e", 40),
		migrationBlob: strings.Repeat("f", 40),
	}
	proof := gitcheck.IntegrationProof{Passed: true, Tree: key.tree, Checks: key.checks}
	storeIntegrationProof(key, proof)
	if _, ok := lookupIntegrationProof(key); !ok {
		t.Fatal("expected cache hit for exact key")
	}
	other := key
	other.migrationBlob = strings.Repeat("1", 40)
	if _, ok := lookupIntegrationProof(other); ok {
		t.Fatal("reused cached proof after migrationBlob change")
	}
}
