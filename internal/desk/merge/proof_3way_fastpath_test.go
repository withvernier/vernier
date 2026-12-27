package merge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/eval"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

func goFastPathCmdWithLog(logPath, baseCmd string) (cmd string, useInlineEnv bool) {
	prefix := "VRN_TEST_3WAY_A_LOG=" + logPath
	if isSafeEnvAssignment(prefix) {
		return prefix + " " + baseCmd, true
	}
	return baseCmd, false
}

func initGoFastPathRepo(t *testing.T, fallbackLogPath string) (gitcheck.Repository, func(...string) string, func(string, string) string) {
	t.Helper()
	repo, runGit, commitFile := initSuiteGitRepo(t)
	aTestBody := `package a

import (
	"os"
	"testing"

	"example.com/fastpath/pkg/testutil"
)

func TestA(t *testing.T) {
	if logPath := os.Getenv("VRN_TEST_3WAY_A_LOG"); logPath != "" {
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("run\n")
		_ = f.Close()
	}
	if A() != testutil.Want() {
		t.Fatalf("A() = %d, want %d", A(), testutil.Want())
	}
}
`
	if fallbackLogPath != "" {
		aTestBody = strings.Replace(aTestBody,
			`if logPath := os.Getenv("VRN_TEST_3WAY_A_LOG"); logPath != "" {`,
			`logPath := os.Getenv("VRN_TEST_3WAY_A_LOG"); if logPath == "" { logPath = `+strconv.Quote(fallbackLogPath)+` }; if logPath != "" {`,
			1,
		)
	}
	files := map[string]string{
		"go.mod":               "module example.com/fastpath\n\ngo 1.24\n",
		"pkg/shared/shared.go": "package shared\n\nfunc Value() int { return 1 }\n",
		"pkg/mid/mid.go":       "package mid\n\nimport \"example.com/fastpath/pkg/shared\"\n\nfunc Mid() int { return shared.Value() }\n",
		"pkg/testutil/util.go": "package testutil\n\nfunc Want() int { return 1 }\n",
		"pkg/a/a.go":           "package a\n\nimport \"example.com/fastpath/pkg/mid\"\n\nfunc A() int { return mid.Mid() }\n",
		"pkg/a/a_test.go":      aTestBody,
		"pkg/b/b.go":           "package b\n\nfunc B() int { return 2 }\n",
		"pkg/b/b_test.go":      "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) { if B() != 2 { t.Fatal(B()) } }\n",
	}
	for rel, body := range files {
		full := filepath.Join(repo.Path, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")
	runGit("commit", "-m", "init go fastpath fixture")
	return repo, runGit, commitFile
}

func makeThreeWayMergedCommit(t *testing.T, runGit func(...string) string, targetHead, branchSHA string) (mergedSHA, mergedTree string) {
	t.Helper()
	mergeTree := runGit("merge-tree", "--write-tree", targetHead, branchSHA)
	mergeTree = strings.Fields(mergeTree)[0]
	mergedSHA = runGit("commit-tree", mergeTree, "-p", targetHead, "-p", branchSHA, "-m", "3-way merge")
	mergedTree = runGit("rev-parse", "--verify", mergedSHA+"^{tree}")
	return mergedSHA, mergedTree
}

func TestPackageScopedFastPathCommandParser(t *testing.T) {
	t.Parallel()
	validCases := []struct {
		cmd  string
		want []goTestPackageSpec
	}{
		{
			cmd:  "go test ./pkg/a",
			want: []goTestPackageSpec{{dir: "pkg/a", recursive: false}},
		},
		{
			cmd:  "GOMAXPROCS=2 go test -race -count=1 ./internal/desk/plugindesk/... -run 'TestFoo|TestBar'",
			want: []goTestPackageSpec{{dir: "internal/desk/plugindesk", recursive: true}},
		},
		{
			cmd:  "go test -p 2 -timeout=60s ./pkg/a ./pkg/b/...",
			want: []goTestPackageSpec{{dir: "pkg/a", recursive: false}, {dir: "pkg/b", recursive: true}},
		},
	}
	for _, tc := range validCases {
		got, ok := parseGoTestPackageSpecs(tc.cmd)
		if !ok || !slices.Equal(got, tc.want) {
			t.Fatalf("parseGoTestPackageSpecs(%q) = (%+v, %v), want (%+v, true)", tc.cmd, got, ok, tc.want)
		}
	}

	rejectCases := []string{
		"",
		"echo ok",
		"go build ./pkg/a",
		"go test",
		"go test .",
		"go test ./",
		"go test ./...",
		"go test ../pkg/a",
		"go test ./pkg/a/a_test.go",
		"go test ./pkg/a && echo hi",
		"go test ./pkg/a; true",
		"go test ./pkg/a | cat",
		"go test -tags=integration ./pkg/a",
		"go test -C sub ./pkg/a",
		"go test -overlay o.json ./pkg/a",
		"go test -unknown ./pkg/a",
		"go test ./pkg/a -args -foo",
		"GOFLAGS=-tags=extra go test ./pkg/a",
		"go test -run 'unterminated ./pkg/a",
	}
	for _, cmd := range rejectCases {
		if specs, ok := parseGoTestPackageSpecs(cmd); ok {
			t.Errorf("parseGoTestPackageSpecs(%q) unexpectedly succeeded: %+v", cmd, specs)
		}
	}
}

func TestPackageScopedFastPathDisjointMainChangeReusesProof(t *testing.T) {
	tmp := t.TempDir()
	aLog := filepath.Join(tmp, "pkg-a.log")
	starLog := filepath.Join(tmp, "star.log")
	holdLog := filepath.Join(tmp, "holdout.log")
	pkgACmd, inlineEnv := goFastPathCmdWithLog(aLog, "go test -count=1 ./pkg/a")
	fallbackLog := ""
	if !inlineEnv {
		fallbackLog = aLog
	}

	repo, runGit, commitFile := initGoFastPathRepo(t, fallbackLog)
	commitFile(".vernier/migration-dirs", "migrations\n")
	commitFile("migrations/001_init.sql", "SELECT 1;\n")
	base := runGit("rev-parse", "main")

	// Branch touches pkg/a only.
	runGit("switch", "-c", "feat/pkg-a", base)
	candSHA := commitFile("pkg/a/extra.go", "package a\n\nconst Extra = 42\n")
	candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")

	starCmd := "go build ./... && echo star >> " + shellQuote(starLog)
	holdCmd := "echo hold >> " + shellQuote(holdLog)

	_, aReport := makeRealEvalProof(t, repo, candSHA, "pkg-a", pkgACmd)
	_, starReport := makeRealEvalProof(t, repo, candSHA, "*", starCmd)
	_, holdReport := makeRealEvalProof(t, repo, candSHA, "holdout-check", holdCmd)
	if got := countLines(aLog); got != 1 {
		t.Fatalf("setup eval expected 1 pkg-a run, got %d", got)
	}

	// Main advances with a disjoint change in pkg/b.
	runGit("switch", "main")
	mainHead := commitFile("pkg/b/b.go", "package b\n\nfunc B() int { return 2 }\nconst Disjoint = true\n")
	mergedSHA, mergedTree := makeThreeWayMergedCommit(t, runGit, mainHead, candSHA)
	if mergedTree == candTree {
		t.Fatal("expected distinct tree on 3-way merge")
	}

	policyJSON, err := json.Marshal(map[string]any{
		"*":             map[string]any{"command": starCmd, "accept_verified_scenarios": true},
		"pkg-a":         map[string]any{"command": pkgACmd, "paths": []string{"pkg/a/"}},
		"holdout-check": map[string]any{"command": holdCmd, "holdout": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", string(policyJSON))

	data := makeSnapshotWithEvidence(t, repo.Key, candSHA,
		openspec.ScenarioEvidence{Scenario: "pkg-a", Required: true, Test: pkgACmd, Status: openspec.EvidencePassed, SHA: candSHA, TreeSHA: candTree, Report: eval.FormatEvalScenarioReport(aReport)},
		openspec.ScenarioEvidence{Scenario: "*", Required: true, Test: starCmd, Status: openspec.EvidencePassed, SHA: candSHA, TreeSHA: candTree, Report: eval.FormatEvalScenarioReport(starReport)},
		openspec.ScenarioEvidence{Scenario: "holdout-check", Required: true, Test: holdCmd, Status: openspec.EvidencePassed, SHA: candSHA, TreeSHA: candTree, Report: eval.FormatEvalScenarioReport(holdReport)},
	)
	plan := gitcheck.Integration{
		TargetHead: mainHead,
		SHA:        candSHA,
		Commits:    []string{candSHA},
		MergeMode:  gitcheck.MergeModeThreeWay,
	}
	suite, err := IntegrationSuite(t.Context(), repo, mainHead, []gitcheck.Integration{plan}, data, false)
	if err != nil {
		t.Fatalf("IntegrationSuite failed: %v", err)
	}
	proof, err := suite.Run(repo)(t.Context(), mergedSHA)
	if err != nil || !suite.Confirms(proof, mergedTree) {
		t.Fatalf("3-way Suite.Run failed: proof=%+v err=%v", proof, err)
	}
	if runs := countLines(aLog); runs != 1 {
		t.Fatalf("expected disjoint pkg-a check to be reused (1 setup run), got %d", runs)
	}
	if runs := countLines(starLog); runs != 2 {
		t.Fatalf("expected wildcard * (go build ./...) to ALWAYS run on 3-way merge (2 runs), got %d", runs)
	}
	if runs := countLines(holdLog); runs != 2 {
		t.Fatalf("expected holdout check to ALWAYS run on 3-way merge (2 runs), got %d", runs)
	}

	// Verify git diff --check STILL catches trailing whitespace on 3-way merge even when pkg-a is reused.
	runGit("switch", "-c", "feat/pkg-a-ws", base)
	wsSHA := commitFile("pkg/a/ws.go", "package a\n\nconst WS = 1   \n")
	wsTree := runGit("rev-parse", "--verify", wsSHA+"^{tree}")
	_, wsReport := makeRealEvalProof(t, repo, wsSHA, "pkg-a", pkgACmd)
	wsMerged, _ := makeThreeWayMergedCommit(t, runGit, mainHead, wsSHA)
	wsData := makeSnapshotWithEvidence(t, repo.Key, wsSHA,
		openspec.ScenarioEvidence{Scenario: "pkg-a", Required: true, Test: pkgACmd, Status: openspec.EvidencePassed, SHA: wsSHA, TreeSHA: wsTree, Report: eval.FormatEvalScenarioReport(wsReport)},
	)
	wsPlan := gitcheck.Integration{TargetHead: mainHead, SHA: wsSHA, Commits: []string{wsSHA}, MergeMode: gitcheck.MergeModeThreeWay}
	wsSuite, err := IntegrationSuite(t.Context(), repo, mainHead, []gitcheck.Integration{wsPlan}, wsData, false)
	if err != nil {
		t.Fatalf("ws IntegrationSuite failed: %v", err)
	}
	if _, err := wsSuite.Run(repo)(t.Context(), wsMerged); err == nil {
		t.Fatal("expected git diff --check to reject trailing whitespace on 3-way merge")
	}

	// Verify migration version guard STILL rejects duplicate migrations on 3-way merge.
	runGit("switch", "-c", "feat/pkg-a-mig", base)
	migSHA := commitFile("migrations/001_dup.sql", "SELECT 2;\n")
	migTree := runGit("rev-parse", "--verify", migSHA+"^{tree}")
	migProof, _ := makeRealEvalProof(t, repo, migSHA, "pkg-a", pkgACmd)
	migMerged, _ := makeThreeWayMergedCommit(t, runGit, mainHead, migSHA)
	migSuite := Suite{
		ID:               "3way-dup-mig-" + migMerged,
		Commands:         []string{pkgACmd},
		Scenarios:        []string{"pkg-a"},
		SubmittedTreeSHA: migTree,
		VerifiedEvidence: []VerifiedScenarioProof{migProof},
	}
	if _, err := migSuite.Run(repo)(t.Context(), migMerged); err == nil {
		t.Fatal("expected migration version guard to fail on 3-way merge with duplicate migration")
	}
}

func TestPackageScopedFastPathTransitiveDepChangeReruns(t *testing.T) {
	t.Parallel()
	t.Run("transitive production dependency changed on main reruns check", func(t *testing.T) {
		t.Parallel()
		aLog := filepath.Join(t.TempDir(), "trans-prod.log")
		pkgACmd, inlineEnv := goFastPathCmdWithLog(aLog, "go test -count=1 ./pkg/a")
		fallbackLog := ""
		if !inlineEnv {
			fallbackLog = aLog
		}
		repo, runGit, commitFile := initGoFastPathRepo(t, fallbackLog)
		base := runGit("rev-parse", "main")

		runGit("switch", "-c", "feat/trans-prod", base)
		candSHA := commitFile("pkg/a/note.go", "package a\n\nconst Note = 1\n")
		candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")
		proofEv, _ := makeRealEvalProof(t, repo, candSHA, "pkg-a", pkgACmd)

		// Main modifies pkg/shared (pkg/a -> pkg/mid -> pkg/shared).
		runGit("switch", "main")
		mainHead := commitFile("pkg/shared/shared.go", "package shared\n\nfunc Value() int { return 1 }\nconst Updated = true\n")
		mergedSHA, _ := makeThreeWayMergedCommit(t, runGit, mainHead, candSHA)

		suite := Suite{
			ID:               "3way-trans-prod-" + mergedSHA,
			Commands:         []string{pkgACmd},
			Scenarios:        []string{"pkg-a"},
			SubmittedTreeSHA: candTree,
			VerifiedEvidence: []VerifiedScenarioProof{proofEv},
		}
		if _, err := suite.Run(repo)(t.Context(), mergedSHA); err != nil {
			t.Fatalf("Suite.Run failed: %v", err)
		}
		if runs := countLines(aLog); runs != 2 {
			t.Fatalf("expected transitive dep change to force re-run (2 runs), got %d", runs)
		}
	})

	t.Run("test-only dependency changed on main reruns check", func(t *testing.T) {
		t.Parallel()
		aLog := filepath.Join(t.TempDir(), "trans-test.log")
		pkgACmd, inlineEnv := goFastPathCmdWithLog(aLog, "go test -count=1 ./pkg/a")
		fallbackLog := ""
		if !inlineEnv {
			fallbackLog = aLog
		}
		repo, runGit, commitFile := initGoFastPathRepo(t, fallbackLog)
		base := runGit("rev-parse", "main")

		runGit("switch", "-c", "feat/trans-test", base)
		candSHA := commitFile("pkg/a/note.go", "package a\n\nconst Note = 2\n")
		candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")
		proofEv, _ := makeRealEvalProof(t, repo, candSHA, "pkg-a", pkgACmd)

		// Main modifies pkg/testutil imported only by pkg/a/a_test.go.
		runGit("switch", "main")
		mainHead := commitFile("pkg/testutil/util.go", "package testutil\n\nfunc Want() int { return 1 }\nconst Touched = true\n")
		mergedSHA, _ := makeThreeWayMergedCommit(t, runGit, mainHead, candSHA)

		suite := Suite{
			ID:               "3way-trans-test-" + mergedSHA,
			Commands:         []string{pkgACmd},
			Scenarios:        []string{"pkg-a"},
			SubmittedTreeSHA: candTree,
			VerifiedEvidence: []VerifiedScenarioProof{proofEv},
		}
		if _, err := suite.Run(repo)(t.Context(), mergedSHA); err != nil {
			t.Fatalf("Suite.Run failed: %v", err)
		}
		if runs := countLines(aLog); runs != 2 {
			t.Fatalf("expected test-only dep change to force re-run (2 runs), got %d", runs)
		}
	})
}

func TestPackageScopedFastPathGlobalInvalidatorsAndSubtreeRulesRerun(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		cmd      string
		mainPath string
		mainBody string
	}{
		{
			name:     "go.mod change on main forces rerun",
			cmd:      "go test -count=1 ./pkg/a",
			mainPath: "go.mod",
			mainBody: "module example.com/fastpath\n\ngo 1.24\n// comment\n",
		},
		{
			name:     "go.sum change on main forces rerun",
			cmd:      "go test -count=1 ./pkg/a",
			mainPath: "go.sum",
			mainBody: "\n",
		},
		{
			name:     "policy.yaml change on main forces rerun",
			cmd:      "go test -count=1 ./pkg/a",
			mainPath: ".vernier/policy.yaml",
			mainBody: "worktree:\n  bootstrap_cmd: none\n",
		},
		{
			name:     "sql file change on main forces rerun",
			cmd:      "go test -count=1 ./pkg/a",
			mainPath: "sql/002_extra.sql",
			mainBody: "SELECT 2;\n",
		},
		{
			name:     "testdata change inside target package forces rerun",
			cmd:      "go test -count=1 ./pkg/a",
			mainPath: "pkg/a/testdata/fixture.json",
			mainBody: "{}\n",
		},
		{
			name:     "new subpackage under recursive target forces rerun",
			cmd:      "go test -count=1 ./pkg/a/...",
			mainPath: "pkg/a/sub/sub.go",
			mainBody: "package sub\n\nconst S = 1\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			aLog := filepath.Join(t.TempDir(), "inv.log")
			cmd, inlineEnv := goFastPathCmdWithLog(aLog, tc.cmd)
			fallbackLog := ""
			if !inlineEnv {
				fallbackLog = aLog
			}
			repo, runGit, commitFile := initGoFastPathRepo(t, fallbackLog)
			base := runGit("rev-parse", "main")

			runGit("switch", "-c", "feat/inv", base)
			candSHA := commitFile("pkg/a/feat.go", "package a\n\nconst Feat = 1\n")
			candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")
			proofEv, _ := makeRealEvalProof(t, repo, candSHA, "pkg-a", cmd)

			runGit("switch", "main")
			mainHead := commitFile(tc.mainPath, tc.mainBody)
			mergedSHA, _ := makeThreeWayMergedCommit(t, runGit, mainHead, candSHA)

			suite := Suite{
				ID:               "3way-inv-" + mergedSHA,
				Commands:         []string{cmd},
				Scenarios:        []string{"pkg-a"},
				SubmittedTreeSHA: candTree,
				VerifiedEvidence: []VerifiedScenarioProof{proofEv},
			}
			if _, err := suite.Run(repo)(t.Context(), mergedSHA); err != nil {
				t.Fatalf("Suite.Run failed: %v", err)
			}
			if runs := countLines(aLog); runs != 2 {
				t.Fatalf("%s: expected fail-closed re-run (2 runs), got %d", tc.name, runs)
			}
		})
	}
}

func setupFailClosedGuardFixture(t *testing.T, fallbackLog string) (gitcheck.Repository, string, string, string) {
	t.Helper()
	repo, runGit, commitFile := initGoFastPathRepo(t, fallbackLog)
	base := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/guards", base)
	candSHA := commitFile("pkg/a/guard.go", "package a\n\nconst Guard = 1\n")
	candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")

	runGit("switch", "main")
	mainHead := commitFile("pkg/b/other.go", "package b\n\nconst Other = 1\n")
	mergedSHA, _ := makeThreeWayMergedCommit(t, runGit, mainHead, candSHA)
	return repo, candSHA, candTree, mergedSHA
}

func TestPackageScopedFastPathFailClosedGuards(t *testing.T) {
	t.Parallel()
	sharedRepo, sharedCandSHA, sharedCandTree, sharedMergedSHA := setupFailClosedGuardFixture(t, "")
	pkgACmd := "go test -count=1 ./pkg/a"

	for _, tc := range []struct {
		name     string
		scenario string
		cmd      string
		mutate   func(*VerifiedScenarioProof)
	}{
		{
			name:     "wildcard scenario * is never skipped",
			scenario: "*",
			cmd:      pkgACmd,
		},
		{
			name:     "dirty proof is never reused",
			scenario: "pkg-a",
			cmd:      pkgACmd,
			mutate:   func(p *VerifiedScenarioProof) { p.Dirty = true },
		},
		{
			name:     "accept_verified false is never reused",
			scenario: "pkg-a",
			cmd:      pkgACmd,
			mutate:   func(p *VerifiedScenarioProof) { p.AcceptVerified = false },
		},
		{
			name:     "missing evidence_sha256 is never reused",
			scenario: "pkg-a",
			cmd:      pkgACmd,
			mutate:   func(p *VerifiedScenarioProof) { p.EvidenceSHA256 = "" },
		},
		{
			name:     "repo-wide go test ./... is never skipped",
			scenario: "all-go",
			cmd:      "go test -count=1 ./...",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			aLog := filepath.Join(t.TempDir(), "guard.log")
			cmd, inlineEnv := goFastPathCmdWithLog(aLog, tc.cmd)
			repo, candSHA, candTree, mergedSHA := sharedRepo, sharedCandSHA, sharedCandTree, sharedMergedSHA
			if !inlineEnv {
				repo, candSHA, candTree, mergedSHA = setupFailClosedGuardFixture(t, aLog)
			}
			proofEv, _ := makeRealEvalProof(t, repo, candSHA, tc.scenario, cmd)
			if tc.mutate != nil {
				tc.mutate(&proofEv)
			}
			suite := Suite{
				ID:               "3way-guard-" + tc.name + "-" + mergedSHA,
				Commands:         []string{cmd},
				Scenarios:        []string{tc.scenario},
				SubmittedTreeSHA: candTree,
				VerifiedEvidence: []VerifiedScenarioProof{proofEv},
			}
			if _, err := suite.Run(repo)(t.Context(), mergedSHA); err != nil {
				t.Fatalf("Suite.Run failed: %v", err)
			}
			if runs := countLines(aLog); runs != 2 {
				t.Fatalf("%s: expected fail-closed re-run (2 runs), got %d", tc.name, runs)
			}
		})
	}
}

func TestPackageScopedFastPathEmbedFileChangeReruns(t *testing.T) {
	t.Parallel()
	aLog := filepath.Join(t.TempDir(), "embed.log")
	pkgACmd, inlineEnv := goFastPathCmdWithLog(aLog, "go test -count=1 ./pkg/a")
	fallbackLog := ""
	if !inlineEnv {
		fallbackLog = aLog
	}
	repo, runGit, commitFile := initGoFastPathRepo(t, fallbackLog)
	commitFile("pkg/shared/assets/data.txt", "v1\n")
	commitFile("pkg/shared/embed.go", "package shared\n\nimport _ \"embed\"\n\n//go:embed assets/data.txt\nvar Embedded string\n")
	base := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/embed", base)
	candSHA := commitFile("pkg/a/emb.go", "package a\n\nconst Emb = 1\n")
	candTree := runGit("rev-parse", "--verify", candSHA+"^{tree}")
	proofEv, _ := makeRealEvalProof(t, repo, candSHA, "pkg-a", pkgACmd)

	// Main changes an embedded asset inside transitive dep pkg/shared.
	runGit("switch", "main")
	mainHead := commitFile("pkg/shared/assets/data.txt", "v2\n")
	mergedSHA, _ := makeThreeWayMergedCommit(t, runGit, mainHead, candSHA)

	suite := Suite{
		ID:               "3way-embed-" + mergedSHA,
		Commands:         []string{pkgACmd},
		Scenarios:        []string{"pkg-a"},
		SubmittedTreeSHA: candTree,
		VerifiedEvidence: []VerifiedScenarioProof{proofEv},
	}
	if _, err := suite.Run(repo)(t.Context(), mergedSHA); err != nil {
		t.Fatalf("Suite.Run failed: %v", err)
	}
	if runs := countLines(aLog); runs != 2 {
		t.Fatalf("expected //go:embed asset change in transitive dep to force re-run (2 runs), got %d", runs)
	}
	_ = os.Remove(aLog)
}
