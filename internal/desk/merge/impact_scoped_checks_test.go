package merge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func initImpactScopedRepo(t *testing.T) (gitcheck.Repository, func(...string) string, func(string, string) string) {
	t.Helper()
	repo, runGit, commitFile := initSuiteGitRepo(t)
	commitFile("go.mod", "module example.com/impact\n\ngo 1.24\n")
	commitFile(".vernier/policy.yaml", "version: 1\n")
	commitFile("internal/alpha/alpha.go", "package alpha\n\nfunc Value() int { return 1 }\n")
	commitFile("internal/alpha/alpha_test.go", makeLoggingGoTest("alpha", "VRN_IMPACT_ALPHA_LOG", "Value() != 1"))
	commitFile("internal/beta/beta.go", "package beta\n\nimport \"example.com/impact/internal/alpha\"\n\nfunc Double() int { return alpha.Value() * 2 }\n")
	commitFile("internal/beta/beta_test.go", makeLoggingGoTest("beta", "VRN_IMPACT_BETA_LOG", "Double() != 2"))
	commitFile("internal/outer/outer.go", "package outer\n\nimport \"example.com/impact/internal/beta\"\n\nfunc Quad() int { return beta.Double() * 2 }\n")
	commitFile("internal/outer/outer_test.go", makeLoggingGoTest("outer", "VRN_IMPACT_OUTER_LOG", "Quad() != 4"))
	commitFile("internal/testdep/dep_test.go", "package testdep\n\nimport (\n\t\"testing\"\n\t\"example.com/impact/internal/alpha\"\n)\n\nfunc TestAlphaViaTestImport(t *testing.T) {\n\tif alpha.Value() != 1 {\n\t\tt.Fatal(alpha.Value())\n\t}\n}\n")
	commitFile("internal/gamma/gamma.go", "package gamma\n\nfunc Unrelated() int { return 9 }\n")
	commitFile("internal/gamma/gamma_test.go", makeLoggingGoTest("gamma", "VRN_IMPACT_GAMMA_LOG", "Unrelated() != 9"))
	commitFile("internal/notests/notests.go", "package notests\n\nfunc Pure() int { return 7 }\n")
	commitFile("pkg/shared/shared.go", "package shared\n\nfunc Shared() int { return 3 }\n")
	commitFile("web/src/App.tsx", "export const App = () => 'ok'\n")
	commitFile("plugins/jira/go.mod", "module example.com/impact/plugins/jira\n\ngo 1.24\n")
	commitFile("plugins/jira/client.go", "package jira\n\nfunc Ping() bool { return true }\n")
	commitFile("plugins/office/go.mod", "module example.com/impact/plugins/office\n\ngo 1.24\n")
	commitFile("plugins/office/doc.go", "package office\n\nfunc Ready() bool { return true }\n")
	return repo, runGit, commitFile
}

func makeLoggingGoTest(pkg, envVar, failCond string) string {
	return "package " + pkg + "\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc Test" +
		strings.ToUpper(pkg[:1]) + pkg[1:] + "(t *testing.T) {\n" +
		"\tif p := os.Getenv(\"" + envVar + "\"); p != \"\" {\n" +
		"\t\tf, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)\n" +
		"\t\tif err != nil { t.Fatal(err) }\n" +
		"\t\t_, _ = f.WriteString(\"run\\n\")\n\t\t_ = f.Close()\n\t}\n" +
		"\tif " + failCond + " { t.Fatal(\"check failed\") }\n}\n"
}

func TestImpactScopedMergeChecksDocsOnly(t *testing.T) {
	repo, runGit, commitFile := initImpactScopedRepo(t)
	base := runGit("rev-parse", "main")
	runGit("switch", "-c", "feat/docs-only", base)
	head := commitFile("docs/guide.md", "# Guide\n")

	scope, err := ClassifyImpact(t.Context(), repo.Path, head, []string{"README.md", "docs/guide.md", "openspec/specs/a/spec.md"})
	if err != nil {
		t.Fatalf("ClassifyImpact failed: %v", err)
	}
	if scope.FullRun || !scope.DocsOnly || scope.WebTouched || len(scope.AffectedGoPkgs) != 0 || len(scope.Plugins) != 0 {
		t.Fatalf("unexpected docs-only scope: %+v", scope)
	}

	diffCmd := "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + base + " HEAD --"
	cmds := []string{
		diffCmd, "go test -race -count=1 ./...", "go vet ./...", "make test-go",
		"cd web && bun test", "make test-web", "cd plugins/jira && go test -race ./...",
		"make test-plugins", "echo holdout", "vrn agent spec validate",
	}
	scenarios := []string{
		"git diff --check", "*", "go-vet", "make-go", "web", "make-web", "jira", "plugins", "holdout-a4", "spec-validate",
	}
	planned, plannedSc := PlanImpactScopedCommands(scope, cmds, scenarios, []string{"holdout-a4"}, nil)
	wantCmds := []string{diffCmd, "echo holdout", "vrn agent spec validate"}
	wantSc := []string{"git diff --check", "holdout-a4", "spec-validate"}
	if !slices.Equal(planned, wantCmds) || !slices.Equal(plannedSc, wantSc) {
		t.Fatalf("docs-only planned = (%v, %v), want (%v, %v)", planned, plannedSc, wantCmds, wantSc)
	}

	// Testdata .txt inside a Go package must NOT be classified as docs-only.
	tdScope, err := ClassifyImpact(t.Context(), repo.Path, head, []string{"internal/alpha/testdata/sample.txt"})
	if err != nil || tdScope.DocsOnly || tdScope.FullRun || !slices.Contains(tdScope.GoPackages, "internal/alpha") {
		t.Fatalf("expected testdata .txt to target internal/alpha, got %+v err=%v", tdScope, err)
	}

	// //go:embed .md inside a Go package must mark that package as affected.
	commitFile("internal/alpha/embed.md", "hello\n")
	embHead := commitFile("internal/alpha/embed.go", "package alpha\n\nimport _ \"embed\"\n\n//go:embed embed.md\nvar Doc string\n")
	embScope, err := ClassifyImpact(t.Context(), repo.Path, embHead, []string{"internal/alpha/embed.md"})
	if err != nil || embScope.DocsOnly || embScope.FullRun || !slices.Contains(embScope.GoPackages, "internal/alpha") {
		t.Fatalf("expected embedded .md to target internal/alpha, got %+v err=%v", embScope, err)
	}
}

func TestImpactScopedMergeChecksWebOnly(t *testing.T) {
	repo, runGit, commitFile := initImpactScopedRepo(t)
	base := runGit("rev-parse", "main")
	runGit("switch", "-c", "feat/web-only", base)
	head := commitFile("web/src/App.tsx", "export const App = () => 'v2'\n")

	scope, err := ClassifyImpact(t.Context(), repo.Path, head, []string{"web/src/App.tsx", "web/src/components/Card.tsx"})
	if err != nil {
		t.Fatalf("ClassifyImpact failed: %v", err)
	}
	if scope.FullRun || scope.DocsOnly || !scope.WebTouched || len(scope.AffectedGoPkgs) != 0 || len(scope.Plugins) != 0 {
		t.Fatalf("unexpected web-only scope: %+v", scope)
	}

	cmds := []string{
		"git diff --check", "go test -race -count=1 ./...", "go vet ./...",
		"go test -count=1 ./internal/alpha", "make test-go",
		"cd web && bun test", "bun --cwd web run build", "make test-web",
		"cd plugins/jira && go test -race ./...", "make test-plugins",
	}
	planned, _ := PlanImpactScopedCommands(scope, cmds, nil, nil, nil)
	want := []string{"git diff --check", "cd web && bun test", "bun --cwd web run build", "make test-web"}
	if !slices.Equal(planned, want) {
		t.Fatalf("web-only planned = %v, want %v", planned, want)
	}
}

func TestImpactScopedMergeChecksLocalGoAndReverseDeps(t *testing.T) {
	repo, runGit, commitFile := initImpactScopedRepo(t)
	base := runGit("rev-parse", "main")
	runGit("switch", "-c", "feat/local-go", base)
	head := commitFile("internal/alpha/extra.go", "package alpha\n\nconst Extra = 1\n")

	scope, err := ClassifyImpact(t.Context(), repo.Path, head, []string{"internal/alpha/extra.go"})
	if err != nil {
		t.Fatalf("ClassifyImpact failed: %v", err)
	}
	if scope.FullRun || scope.DocsOnly || scope.WebTouched || len(scope.Plugins) != 0 {
		t.Fatalf("unexpected local Go scope: %+v", scope)
	}
	wantGo := []string{"internal/alpha"}
	wantRev := []string{"internal/beta", "internal/testdep"}
	wantAffected := []string{"internal/alpha", "internal/beta", "internal/testdep"}
	if !slices.Equal(scope.GoPackages, wantGo) || !slices.Equal(scope.ReverseDependents, wantRev) || !slices.Equal(scope.AffectedGoPkgs, wantAffected) {
		t.Fatalf("scope = (go=%v rev=%v affected=%v), want (%v, %v, %v)",
			scope.GoPackages, scope.ReverseDependents, scope.AffectedGoPkgs, wantGo, wantRev, wantAffected)
	}

	cmds := []string{
		"git diff --check", "GOMAXPROCS=2 go test -race -count=1 ./...", "go vet ./...",
		"go test -count=1 ./internal/alpha", "go test -count=1 ./internal/beta/...",
		"go test -count=1 ./internal/gamma", "go test -count=1 ./internal/outer",
		"cd web && bun test", "cd plugins/jira && go test -race ./...",
	}
	hasTests := map[string]bool{"internal/alpha": true, "internal/beta": true, "internal/testdep": true}
	planned, _ := PlanImpactScopedCommands(scope, cmds, nil, nil, hasTests)
	want := []string{
		"git diff --check",
		"GOMAXPROCS=2 go test -race -count=1 ./internal/alpha ./internal/beta ./internal/testdep",
		"go vet ./internal/alpha ./internal/beta ./internal/testdep",
		"go test -count=1 ./internal/alpha",
		"go test -count=1 ./internal/beta/...",
	}
	if !slices.Equal(planned, want) {
		t.Fatalf("local Go planned = %v, want %v", planned, want)
	}

	// Affected set with zero test files keeps full `go test ./...` (fail-closed for eval no-test-files guard).
	noTestScope, err := ClassifyImpact(t.Context(), repo.Path, head, []string{"internal/notests/notests.go"})
	if err != nil {
		t.Fatalf("ClassifyImpact notests failed: %v", err)
	}
	kept, _ := PlanImpactScopedCommands(noTestScope, []string{"go test -count=1 ./..."}, nil, nil, map[string]bool{"internal/notests": false})
	if !slices.Equal(kept, []string{"go test -count=1 ./..."}) {
		t.Fatalf("expected fail-closed full go test when affected packages have no tests, got %v", kept)
	}
}

func TestImpactScopedMergeChecksPluginIsolated(t *testing.T) {
	repo, runGit, commitFile := initImpactScopedRepo(t)
	base := runGit("rev-parse", "main")
	runGit("switch", "-c", "feat/plugin-jira", base)
	head := commitFile("plugins/jira/client.go", "package jira\n\nfunc Ping() bool { return true }\nconst V = 2\n")

	scope, err := ClassifyImpact(t.Context(), repo.Path, head, []string{"plugins/jira/client.go"})
	if err != nil {
		t.Fatalf("ClassifyImpact plugin failed: %v", err)
	}
	if scope.FullRun || scope.DocsOnly || scope.WebTouched || len(scope.AffectedGoPkgs) != 0 || !slices.Equal(scope.Plugins, []string{"jira"}) {
		t.Fatalf("unexpected plugin scope: %+v", scope)
	}

	cmds := []string{
		"git diff --check", "go test -race -count=1 ./...", "go test ./internal/alpha",
		"cd web && bun test", "cd plugins/jira && go test -race ./...",
		"cd plugins/office && go test -race ./...", "make test-plugins",
	}
	planned, _ := PlanImpactScopedCommands(scope, cmds, nil, nil, nil)
	want := []string{"git diff --check", "cd plugins/jira && go test -race ./...", "make test-plugins"}
	if !slices.Equal(planned, want) {
		t.Fatalf("plugin planned = %v, want %v", planned, want)
	}
}

func TestImpactScopedMergeChecksFailClosedTriggers(t *testing.T) {
	repo, runGit, _ := initImpactScopedRepo(t)
	head := runGit("rev-parse", "main")

	triggers := []struct {
		name  string
		paths []string
	}{
		{"empty_diff", nil},
		{"go_mod", []string{"go.mod"}},
		{"go_sum", []string{"go.sum"}},
		{"plugin_go_mod", []string{"plugins/jira/go.mod"}},
		{"shared_pkg", []string{"pkg/shared/shared.go"}},
		{"sql_migration", []string{"migrations/001_init.sql"}},
		{"desk_sql_migration", []string{"internal/desk/sql/migrations/002_idx.sql"}},
		{"sqlc_yaml", []string{"sqlc.yaml"}},
		{"policy_yaml", []string{".vernier/policy.yaml"}},
		{"vrn_checks_json", []string{".vrn/checks.json"}},
		{"makefile", []string{"Makefile"}},
		{"mk_include", []string{"mk/test.mk"}},
		{"web_package_json", []string{"web/package.json"}},
		{"web_bun_lock", []string{"web/bun.lock"}},
		{"security_perimeter", []string{"internal/security/auth.go"}},
		{"eval_perimeter", []string{"internal/eval/evaluator.go"}},
		{"mergepolicy_perimeter", []string{"internal/desk/mergepolicy/parse.go"}},
		{"gitcheck_perimeter", []string{"internal/gitcheck/gitcheck.go"}},
		{"agent_hooks", []string{".agents/hooks.json"}},
		{"scripts_ci", []string{"scripts/test-go.sh"}},
		{"unknown_root_file", []string{"Dockerfile"}},
		{"mixed_local_and_fail_closed", []string{"internal/alpha/alpha.go", "pkg/shared/shared.go"}},
		{"deleted_go_package", []string{"internal/deleted/gone.go"}},
	}

	fullCmds := []string{"git diff --check", "go test -race -count=1 ./...", "cd web && bun test"}
	fullSc := []string{"git diff --check", "*", "web"}
	for _, tc := range triggers {
		t.Run(tc.name, func(t *testing.T) {
			scope, err := ClassifyImpact(t.Context(), repo.Path, head, tc.paths)
			if err != nil {
				t.Fatalf("ClassifyImpact(%v) error: %v", tc.paths, err)
			}
			if !scope.FullRun || scope.FullRunReason == "" {
				t.Fatalf("expected FullRun=true for %s (%v), got %+v", tc.name, tc.paths, scope)
			}
			planned, plannedSc := PlanImpactScopedCommands(scope, fullCmds, fullSc, nil, nil)
			if !slices.Equal(planned, fullCmds) || !slices.Equal(plannedSc, fullSc) {
				t.Fatalf("fail-closed trigger %s altered commands: got (%v, %v)", tc.name, planned, plannedSc)
			}
		})
	}
}

func TestImpactScopedMergeChecksProofFFIntegration(t *testing.T) {
	repo, runGit, commitFile := initImpactScopedRepo(t)
	base := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/alpha-ff", base)
	alphaSHA := commitFile("internal/alpha/extra.go", "package alpha\n\nconst Extra = 1\n")
	alphaTree := runGit("rev-parse", "--verify", alphaSHA+"^{tree}")
	alphaProof, _ := makeRealEvalProof(t, repo, alphaSHA, "alpha", "true")

	t.Run("ff_local_go_narrows_and_skips_unrelated_gamma", func(t *testing.T) {
		tmp := t.TempDir()
		alphaLog, betaLog, gammaLog := filepath.Join(tmp, "alpha.log"), filepath.Join(tmp, "beta.log"), filepath.Join(tmp, "gamma.log")
		t.Setenv("VRN_IMPACT_ALPHA_LOG", alphaLog)
		t.Setenv("VRN_IMPACT_BETA_LOG", betaLog)
		t.Setenv("VRN_IMPACT_GAMMA_LOG", gammaLog)

		diffCmd := "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + base + " HEAD --"
		suite := Suite{
			ID: "impact-ff-go-" + alphaSHA, Commands: []string{diffCmd, "go test -count=1 ./...", "cd web && echo web"},
			Scenarios: []string{"git diff --check", "*", "web"}, SubmittedTreeSHA: alphaTree, VerifiedEvidence: []VerifiedScenarioProof{alphaProof},
		}
		proof, err := suite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: alphaSHA}, gitcheck.IntegrationProof{})
		if err != nil || !suite.Confirms(proof, alphaTree) {
			t.Fatalf("FastForwardProof failed: proof=%+v err=%v", proof, err)
		}
		if countLines(alphaLog) != 1 || countLines(betaLog) != 1 || countLines(gammaLog) != 0 {
			t.Fatalf("counts = (alpha=%d beta=%d gamma=%d), want (1, 1, 0)", countLines(alphaLog), countLines(betaLog), countLines(gammaLog))
		}
	})

	t.Run("ff_breaking_change_caught_by_direct_reverse_dependent", func(t *testing.T) {
		runGit("switch", "-c", "feat/alpha-break", base)
		commitFile("internal/alpha/alpha.go", "package alpha\n\nfunc Value() int { return 2 }\n")
		breakSHA := commitFile("internal/alpha/alpha_test.go", makeLoggingGoTest("alpha", "VRN_IMPACT_ALPHA_LOG", "Value() != 2"))
		breakTree := runGit("rev-parse", "--verify", breakSHA+"^{tree}")
		breakProof, _ := makeRealEvalProof(t, repo, breakSHA, "alpha", "true")

		suite := Suite{
			ID: "impact-ff-break-" + breakSHA, Commands: []string{"go test -count=1 ./..."}, Scenarios: []string{"*"},
			SubmittedTreeSHA: breakTree, VerifiedEvidence: []VerifiedScenarioProof{breakProof},
		}
		if _, err := suite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: breakSHA}, gitcheck.IntegrationProof{}); err == nil {
			t.Fatal("expected narrowed merge check to FAIL when direct reverse dependent beta breaks")
		}
	})

	t.Run("ff_web_only_skips_go_and_runs_web_check", func(t *testing.T) {
		runGit("switch", "-c", "feat/web-ff", base)
		webSHA := commitFile("web/src/App.tsx", "export const App = () => 'updated'\n")
		webTree := runGit("rev-parse", "--verify", webSHA+"^{tree}")
		webProof, _ := makeRealEvalProof(t, repo, webSHA, "web-lint", "true")

		tmp := t.TempDir()
		gammaLog, webLog := filepath.Join(tmp, "gamma.log"), filepath.Join(tmp, "web.log")
		t.Setenv("VRN_IMPACT_GAMMA_LOG", gammaLog)
		t.Setenv("VRN_IMPACT_WEB_LOG", webLog)

		webCmd := `cd web && echo ran >> "$VRN_IMPACT_WEB_LOG"`
		diffCmd := "git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check " + base + " HEAD --"
		suite := Suite{
			ID: "impact-ff-web-" + webSHA, Commands: []string{diffCmd, "go test -count=1 ./...", webCmd},
			Scenarios: []string{"git diff --check", "*", "web-test"}, SubmittedTreeSHA: webTree, VerifiedEvidence: []VerifiedScenarioProof{webProof},
		}
		proof, err := suite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: webSHA}, gitcheck.IntegrationProof{})
		if err != nil || !suite.Confirms(proof, webTree) {
			t.Fatalf("web-only FastForwardProof failed: proof=%+v err=%v", proof, err)
		}
		if countLines(gammaLog) != 0 || countLines(webLog) != 1 {
			t.Fatalf("counts = (gamma=%d web=%d), want (0, 1)", countLines(gammaLog), countLines(webLog))
		}
	})
}

func TestImpactScopedMergeChecksProofThreeWayAndFailClosed(t *testing.T) {
	repo, runGit, commitFile := initImpactScopedRepo(t)
	base := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/alpha-3w", base)
	alphaSHA := commitFile("internal/alpha/extra.go", "package alpha\n\nconst ThreeWay = 1\n")
	alphaTree := runGit("rev-parse", "--verify", alphaSHA+"^{tree}")
	alphaProof, _ := makeRealEvalProof(t, repo, alphaSHA, "alpha", "true")

	t.Run("fail_closed_without_verified_evidence_or_on_pkg_change", func(t *testing.T) {
		gammaLog := filepath.Join(t.TempDir(), "gamma-fc.log")
		t.Setenv("VRN_IMPACT_GAMMA_LOG", gammaLog)

		noEvSuite := Suite{ID: "impact-noev-" + alphaSHA, Commands: []string{"go test -count=1 ./..."}, Scenarios: []string{"*"}}
		if _, err := noEvSuite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: alphaSHA}, gitcheck.IntegrationProof{}); err != nil {
			t.Fatalf("no-evidence run failed: %v", err)
		}
		if countLines(gammaLog) != 1 {
			t.Fatalf("expected full run without VerifiedEvidence (gamma=1), got %d", countLines(gammaLog))
		}

		runGit("switch", "-c", "feat/pkg-touch", base)
		pkgSHA := commitFile("pkg/shared/shared.go", "package shared\n\nfunc Shared() int { return 3 }\nconst Touch = 1\n")
		pkgTree := runGit("rev-parse", "--verify", pkgSHA+"^{tree}")
		pkgProof, _ := makeRealEvalProof(t, repo, pkgSHA, "pkg", "true")
		pkgSuite := Suite{
			ID: "impact-pkg-" + pkgSHA, Commands: []string{"go test -count=1 ./..."}, Scenarios: []string{"*"},
			SubmittedTreeSHA: pkgTree, VerifiedEvidence: []VerifiedScenarioProof{pkgProof},
		}
		if _, err := pkgSuite.FastForwardProof(t.Context(), repo, gitcheck.Integration{TargetHead: base, SHA: pkgSHA}, gitcheck.IntegrationProof{}); err != nil {
			t.Fatalf("pkg fail-closed run failed: %v", err)
		}
		if countLines(gammaLog) != 2 {
			t.Fatalf("expected full run on pkg/ touch (gamma=2), got %d", countLines(gammaLog))
		}
	})

	t.Run("three_way_merge_narrows_and_fails_closed_on_main_gomod", func(t *testing.T) {
		runGit("switch", "main")
		mainDocs := commitFile("docs/changelog.md", "entry\n")
		mergedClean, mergedTree := makeThreeWayMergedCommit(t, runGit, mainDocs, alphaSHA)

		tmp := t.TempDir()
		betaLog, gammaLog := filepath.Join(tmp, "beta-3w.log"), filepath.Join(tmp, "gamma-3w.log")
		t.Setenv("VRN_IMPACT_BETA_LOG", betaLog)
		t.Setenv("VRN_IMPACT_GAMMA_LOG", gammaLog)

		suite := Suite{
			ID: "impact-3way-clean-" + mergedClean, Commands: []string{"go test -count=1 ./..."}, Scenarios: []string{"*"},
			SubmittedTreeSHA: alphaTree, VerifiedEvidence: []VerifiedScenarioProof{alphaProof},
		}
		proof, err := suite.Run(repo)(t.Context(), mergedClean)
		if err != nil || !suite.Confirms(proof, mergedTree) {
			t.Fatalf("3-way narrowed Suite.Run failed: proof=%+v err=%v", proof, err)
		}
		if countLines(betaLog) != 1 || countLines(gammaLog) != 0 {
			t.Fatalf("3-way counts = (beta=%d gamma=%d), want (1, 0)", countLines(betaLog), countLines(gammaLog))
		}

		mainGoMod := commitFile("go.mod", "module example.com/impact\n\ngo 1.24\n// touched\n")
		mergedFC, _ := makeThreeWayMergedCommit(t, runGit, mainGoMod, alphaSHA)
		fcSuite := Suite{
			ID: "impact-3way-fc-" + mergedFC, Commands: []string{"go test -count=1 ./..."}, Scenarios: []string{"*"},
			SubmittedTreeSHA: alphaTree, VerifiedEvidence: []VerifiedScenarioProof{alphaProof},
		}
		if _, err := fcSuite.Run(repo)(t.Context(), mergedFC); err != nil {
			t.Fatalf("3-way fail-closed Suite.Run failed: %v", err)
		}
		if countLines(gammaLog) != 1 {
			t.Fatalf("expected main go.mod change to force full run (gamma=1), got %d", countLines(gammaLog))
		}
		_ = os.Remove(gammaLog)
	})
}
