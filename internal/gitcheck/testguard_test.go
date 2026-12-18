package gitcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnalyzeTestPair_DeletedSkippedAndReduced(t *testing.T) {
	before := []byte(`package sample

import "testing"

func TestAlpha(t *testing.T) {
	if 1 != 1 {
		t.Fatal("boom")
	}
}

func TestBeta(t *testing.T) {
	if 2 != 2 {
		t.Error("bad")
	}
}

func TestGamma(t *testing.T) {
	t.Error("1")
	t.Errorf("2")
	t.Fatal("3")
	t.Fatalf("4")
}
`)
	after := []byte(`package sample

import "testing"

func TestBeta(t *testing.T) {
	t.Skip("flaky")
	if 2 != 2 {
		t.Error("bad")
	}
}

func TestGamma(t *testing.T) {
	t.Error("1")
	t.Errorf("2")
}
`)

	findings, err := AnalyzeTestPair("pkg/sample_test.go", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair failed: %v", err)
	}
	if len(findings) != 3 {
		t.Fatalf("got %d findings, want 3: %+v", len(findings), findings)
	}

	byFunc := map[string]TestWeakeningFinding{}
	for _, f := range findings {
		byFunc[f.Function] = f
	}

	alpha := byFunc["TestAlpha"]
	if alpha.Kind != TestDeleted || alpha.File != "pkg/sample_test.go" || alpha.Line != 5 || alpha.AfterCount != 0 {
		t.Fatalf("unexpected TestAlpha finding: %+v", alpha)
	}

	beta := byFunc["TestBeta"]
	if beta.Kind != TestSkipped || beta.File != "pkg/sample_test.go" || beta.Line != 6 || beta.BeforeCount != 0 || beta.AfterCount != 1 {
		t.Fatalf("unexpected TestBeta finding: %+v", beta)
	}

	gamma := byFunc["TestGamma"]
	if gamma.Kind != AssertionsReduced || gamma.File != "pkg/sample_test.go" || gamma.Line != 12 || gamma.BeforeCount != 4 || gamma.AfterCount != 2 {
		t.Fatalf("unexpected TestGamma finding: %+v", gamma)
	}
}

func TestAnalyzeTestPair_DeletedFileAndHelperOnlyFile(t *testing.T) {
	beforeWithTests := []byte(`package sample

import "testing"

func TestMain(m *testing.M) {}

func Testlowercase(t *testing.T) {
	t.Fatal("not a Go test")
}

func TestOne(t *testing.T) {
	t.Fail()
}

func TestTwo(t *testing.T) {
	t.FailNow()
}
`)
	findings, err := AnalyzeTestPair("deleted_test.go", beforeWithTests, nil)
	if err != nil {
		t.Fatalf("AnalyzeTestPair deleted file failed: %v", err)
	}
	if len(findings) != 3 {
		t.Fatalf("got %d findings, want 3: %+v", len(findings), findings)
	}
	if findings[0].Function != "Testlowercase" || findings[0].Kind != TestDeleted || findings[0].Line != 7 {
		t.Fatalf("unexpected first finding: %+v", findings[0])
	}
	if findings[1].Function != "TestOne" || findings[1].Kind != TestDeleted || findings[1].Line != 11 {
		t.Fatalf("unexpected second finding: %+v", findings[1])
	}
	if findings[2].Function != "TestTwo" || findings[2].Kind != TestDeleted || findings[2].Line != 15 {
		t.Fatalf("unexpected third finding: %+v", findings[2])
	}

	helperOnly := []byte(`package sample

import "testing"

func helperAssert(t *testing.T) {
	t.Helper()
	t.Fatal("x")
}
`)
	findings, err = AnalyzeTestPair("helper_test.go", helperOnly, nil)
	if err != nil {
		t.Fatalf("AnalyzeTestPair helper-only file failed: %v", err)
	}
	if len(findings) != 1 || findings[0].Function != "helperAssert" || findings[0].Kind != TestDeleted {
		t.Fatalf("expected TestDeleted finding for helperAssert deletion, got %+v", findings)
	}
}

func TestAnalyzeTestPair_SkipsVariantsAndPreexistingSkip(t *testing.T) {
	before := []byte(`package sample

import tst "testing"

func TestExistingSkip(t *tst.T) {
	if false {
		t.Skip("already skipped")
	}
	t.Error("check")
}

func TestSubtestSkip(t *tst.T) {
	t.Run("a", func(sub *tst.T) {
		sub.Error("ok")
	})
}
`)
	after := []byte(`package sample

import tst "testing"

func TestExistingSkip(t *tst.T) {
	if false {
		t.Skip("already skipped")
	}
	t.Error("check")
}

func TestSubtestSkip(t *tst.T) {
	t.Run("a", func(sub *tst.T) {
		sub.Skipf("skip %s", "subtest")
		sub.Error("ok")
	})
}

func TestNewSkipped(t *tst.T) {
	t.SkipNow()
}
`)

	findings, err := AnalyzeTestPair("skips_test.go", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair failed: %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("got %d findings, want 2: %+v", len(findings), findings)
	}
	if findings[0].Function != "TestSubtestSkip" || findings[0].Kind != TestSkipped || findings[0].Line != 14 {
		t.Fatalf("unexpected TestSubtestSkip finding: %+v", findings[0])
	}
	if findings[1].Function != "TestNewSkipped" || findings[1].Kind != TestSkipped || findings[1].Line != 20 {
		t.Fatalf("unexpected TestNewSkipped finding: %+v", findings[1])
	}
}

func TestAnalyzeTestPair_AssertionsThresholdsHelpersAndRefactor(t *testing.T) {
	before := []byte(`package sample

import "testing"

func TestSlightReduction(t *testing.T) {
	t.Error("1")
	t.Error("2")
	t.Error("3")
	t.Error("4")
	t.Error("5")
}

func TestZeroed(t *testing.T) {
	t.Fatal("only one")
}

func TestThreeToOne(t *testing.T) {
	t.Error("1")
	t.Error("2")
	t.Error("3")
}

func TestZeroBefore(t *testing.T) {
	_ = 1 + 1
}

func TestHelperRefactor(t *testing.T) {
	assert.Equal(t, 1, 1)
	require.NoError(t, nil)
	t.Error("3")
	t.Fatal("4")
}
`)
	after := []byte(`package sample

import "testing"

func assertPair(tb testing.TB) {
	tb.Helper()
	assert.Equal(tb, 1, 1)
	require.NoError(tb, nil)
}

func recursiveHelper(t *testing.T) {
	t.Helper()
	recursiveHelper(t)
	t.Error("1")
}

func TestSlightReduction(t *testing.T) {
	t.Error("1")
	t.Error("2")
	t.Error("3")
}

func TestZeroed(t *testing.T) {
	_ = assert.New(t)
}

func TestThreeToOne(t *testing.T) {
	t.Error("1")
}

func TestZeroBefore(t *testing.T) {
	_ = 2 + 2
}

func TestHelperRefactor(t *testing.T) {
	for _, tc := range []int{1, 2} {
		_ = tc
		t.Run("case", func(t *testing.T) {
			assertPair(t)
			recursiveHelper(t)
			t.Fatal("4")
		})
	}
}

func TestBrandNew(t *testing.T) {
	t.Fatal("new test")
}
`)

	findings, err := AnalyzeTestPair("refactor_test.go", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair failed: %v", err)
	}
	if len(findings) != 3 {
		t.Fatalf("got %d findings, want 3: %+v", len(findings), findings)
	}
	if findings[0].Function != "TestSlightReduction" || findings[0].Kind != AssertionsReduced || findings[0].BeforeCount != 5 || findings[0].AfterCount != 3 {
		t.Fatalf("unexpected TestSlightReduction finding: %+v", findings[0])
	}
	if findings[1].Function != "TestZeroed" || findings[1].Kind != AssertionsReduced || findings[1].BeforeCount != 1 || findings[1].AfterCount != 0 {
		t.Fatalf("unexpected TestZeroed finding: %+v", findings[1])
	}
	if findings[2].Function != "TestThreeToOne" || findings[2].Kind != AssertionsReduced || findings[2].BeforeCount != 3 || findings[2].AfterCount != 1 {
		t.Fatalf("unexpected TestThreeToOne finding: %+v", findings[2])
	}
}

func TestAnalyzeTestPair_SyntaxErrorFailsClosed(t *testing.T) {
	before := []byte(`package sample
import "testing"
func TestOK(t *testing.T) { t.Fatal("ok") }
`)
	after := []byte(`package sample
import "testing"
func TestOK(t *testing.T) {
`)
	if _, err := AnalyzeTestPair("broken_test.go", before, after); err == nil {
		t.Fatal("expected syntax error to fail closed")
	}
}

func TestComputeTestWeakeningDigest_Deterministic(t *testing.T) {
	f1 := TestWeakeningFinding{Kind: TestDeleted, File: "a_test.go", Function: "TestA", Line: 10, BeforeCount: 2, AfterCount: 0}
	f2 := TestWeakeningFinding{Kind: TestSkipped, File: "b_test.go", Function: "TestB", Line: 20, BeforeCount: 0, AfterCount: 1}
	d1 := ComputeTestWeakeningDigest([]TestWeakeningFinding{f1, f2})
	d2 := ComputeTestWeakeningDigest([]TestWeakeningFinding{f2, f1})
	if len(d1) != 64 || d1 != d2 {
		t.Fatalf("digest not deterministic: %q vs %q", d1, d2)
	}
	f2Changed := f2
	f2Changed.AfterCount = 2
	d3 := ComputeTestWeakeningDigest([]TestWeakeningFinding{f1, f2Changed})
	if d3 == d1 {
		t.Fatalf("expected different digest when findings change: %q", d3)
	}
}

func TestRepositoryCheckTestWeakeningAndWorktree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	git("init", "-b", "main", "--template=")
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0700); err != nil {
		t.Fatal(err)
	}
	testFile := filepath.Join(pkgDir, "calc_test.go")
	baseSrc := `package pkg

import "testing"

func TestAlpha(t *testing.T) {
	t.Fatal("a")
}

func TestBeta(t *testing.T) {
	t.Error("b")
}

func TestGamma(t *testing.T) {
	t.Error("1")
	t.Error("2")
	t.Error("3")
	t.Error("4")
}
`
	if err := os.WriteFile(testFile, []byte(baseSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "pkg/calc_test.go")
	git("commit", "-m", "init tests")
	baseSHA := git("rev-parse", "HEAD")

	repo, err := Open(t.Context(), dir, "main")
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// Clean refactor + new test commit should pass.
	cleanSrc := `package pkg

import "testing"

func checkTwo(t *testing.T) {
	t.Helper()
	t.Error("1")
	t.Error("2")
}

func TestAlpha(t *testing.T) {
	t.Fatal("a")
}

func TestBeta(t *testing.T) {
	t.Error("b")
}

func TestGamma(t *testing.T) {
	checkTwo(t)
	checkTwo(t)
}

func TestDelta(t *testing.T) {
	t.Fatal("new")
}
`
	if err := os.WriteFile(testFile, []byte(cleanSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "pkg/calc_test.go")
	git("commit", "-m", "refactor and add test")
	cleanSHA := git("rev-parse", "HEAD")

	cleanReport, err := repo.CheckTestWeakening(t.Context(), baseSHA, cleanSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening clean failed: %v", err)
	}
	if !cleanReport.Passed || len(cleanReport.Findings) != 0 || len(cleanReport.FilesChecked) != 1 {
		t.Fatalf("expected clean report, got %+v", cleanReport)
	}

	// Weakening commit: delete TestAlpha, skip TestBeta, reduce TestGamma 4 -> 2.
	assertTestWeakeningInCommitsAndWorktree(t, testFile, git, repo, baseSHA, cleanSHA, pkgDir)
}

func assertTestWeakeningInCommitsAndWorktree(t *testing.T, testFile string, git func(args ...string) string, repo Repository, baseSHA string, cleanSHA string, pkgDir string) {
	t.Helper()
	weakSrc := `package pkg

import "testing"

func TestBeta(t *testing.T) {
	t.Skip("temporarily disabled")
	t.Error("b")
}

func TestGamma(t *testing.T) {
	t.Error("1")
	t.Error("2")
}
`
	if err := os.WriteFile(testFile, []byte(weakSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "pkg/calc_test.go")
	git("commit", "-m", "weaken tests")
	weakSHA := git("rev-parse", "HEAD")

	weakReport, err := repo.CheckTestWeakening(t.Context(), baseSHA, weakSHA)
	if err != nil {
		t.Fatalf("CheckTestWeakening weak failed: %v", err)
	}
	if weakReport.Passed || len(weakReport.Findings) != 3 || len(weakReport.Digest) != 64 {
		t.Fatalf("expected 3 findings, got %+v", weakReport)
	}

	// Worktree mode: compare against cleanSHA after uncommitted weakening + untracked skipped test.
	git("reset", "--hard", cleanSHA)
	if err := os.WriteFile(testFile, []byte(weakSrc), 0600); err != nil {
		t.Fatal(err)
	}
	untracked := filepath.Join(pkgDir, "extra_test.go")
	if err := os.WriteFile(untracked, []byte("package pkg\nimport \"testing\"\nfunc TestUntracked(t *testing.T) { t.Skip(\"later\") }\n"), 0600); err != nil {
		t.Fatal(err)
	}

	wtReport, err := repo.CheckWorktreeTestWeakening(t.Context(), cleanSHA, repo.Path)
	if err != nil {
		t.Fatalf("CheckWorktreeTestWeakening failed: %v", err)
	}
	// Relative to cleanSHA: checkTwo deleted, TestAlpha deleted, TestDelta deleted, TestBeta skipped, TestGamma 4->2, TestUntracked skipped = 6 findings.
	if wtReport.Passed || len(wtReport.Findings) != 6 {
		t.Fatalf("expected 6 worktree findings, got %+v", wtReport)
	}

	// Symlink in worktree must be rejected.
	if err := os.Remove(untracked); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(testFile, untracked); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CheckWorktreeTestWeakening(t.Context(), cleanSHA, repo.Path); err == nil {
		t.Fatal("expected symlink rejection in CheckWorktreeTestWeakening")
	}
}

func TestTestGuardFindingsCarryActionableRemediation(t *testing.T) {
	before := []byte(`package sample

import "testing"

func TestDeletedCase(t *testing.T) {
	t.Fatal("must keep")
}

func TestSkippedCase(t *testing.T) {
	t.Error("check")
}

func TestWeakenedCase(t *testing.T) {
	t.Error("1")
	t.Error("2")
	t.Error("3")
	t.Error("4")
}
`)
	after := []byte(`package sample

import "testing"

func TestSkippedCase(t *testing.T) {
	t.Skip("skipping")
	t.Error("check")
}

func TestWeakenedCase(t *testing.T) {
	t.Error("1")
}
`)

	findings, err := AnalyzeTestPair("pkg/remediation_test.go", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair failed: %v", err)
	}
	if len(findings) != 3 {
		t.Fatalf("expected 3 findings, got %d: %+v", len(findings), findings)
	}

	wantRules := map[TestWeakeningKind]string{
		TestDeleted:       "test-guard.deleted-test",
		TestSkipped:       "test-guard.skipped-test",
		AssertionsReduced: "test-guard.weakened-assertion",
	}
	for _, f := range findings {
		if f.Remediation == nil {
			t.Fatalf("finding %+v missing Remediation", f)
		}
		if f.Remediation.RuleID != wantRules[f.Kind] {
			t.Fatalf("kind %s: RuleID = %q, want %q", f.Kind, f.Remediation.RuleID, wantRules[f.Kind])
		}
		if f.Remediation.Violation == "" || f.Remediation.AllowedBoundary == "" || f.Remediation.RemediationHint == "" {
			t.Fatalf("incomplete remediation fields for %s: %+v", f.Kind, f.Remediation)
		}
		if f.Remediation.NextCmd != "vrn agent test-guard -worktree" {
			t.Fatalf("NextCmd = %q, want %q", f.Remediation.NextCmd, "vrn agent test-guard -worktree")
		}
	}
}

func TestAnalyzeTestPair_HardenedASTGuards(t *testing.T) {
	before := []byte(`package sample
import "testing"
func helperCheck(t *testing.T) { t.Helper(); t.Fatal("must check") }
func TestEarlyReturn(t *testing.T) { t.Fatal("real") }
func TestEarlyPanic(t *testing.T) { t.Fatal("real") }
func TestConstFalse(t *testing.T) { t.Error("1"); t.Error("2"); t.Error("3") }
func TestUninvokedClosure(t *testing.T) { t.Fatal("real") }
func TestInvokedClosures(t *testing.T) { t.Error("1"); t.Error("2"); t.Error("3") }
`)
	after := []byte(`package sample
import "testing"
func helperCheck(t *testing.T) { t.Helper() }
func TestEarlyReturn(t *testing.T) { return; t.Fatal("dead after return") }
func TestEarlyPanic(t *testing.T) { panic("stop"); t.Fatal("dead after panic") }
func TestConstFalse(t *testing.T) { if false { t.Error("1") }; if !true { t.Error("2") }; if 0 == 1 { t.Error("3") } }
func TestUninvokedClosure(t *testing.T) { _ = func() { t.Fatal("never called") } }
func TestInvokedClosures(t *testing.T) { func() { t.Error("1") }(); defer func() { t.Error("2") }(); t.Run("s", func(t *testing.T) { t.Error("3") }) }
func TestEmptyNew(t *testing.T) { _ = 1 + 1 }
`)

	findings, err := AnalyzeTestPair("hardened_test.go", before, after)
	if err != nil {
		t.Fatalf("AnalyzeTestPair failed: %v", err)
	}
	byFunc := map[string]TestWeakeningFinding{}
	for _, f := range findings {
		byFunc[f.Function] = f
	}
	wantReduced := []string{"helperCheck", "TestEarlyReturn", "TestEarlyPanic", "TestConstFalse", "TestUninvokedClosure", "TestEmptyNew"}
	if len(findings) != len(wantReduced) {
		t.Fatalf("got %d findings, want %d: %+v", len(findings), len(wantReduced), findings)
	}
	for _, fn := range wantReduced {
		if f, ok := byFunc[fn]; !ok || f.Kind != AssertionsReduced || f.AfterCount != 0 {
			t.Fatalf("expected AssertionsReduced (after=0) for %s, got %+v (found=%v)", fn, f, ok)
		}
	}
	if _, ok := byFunc["TestInvokedClosures"]; ok {
		t.Fatalf("invoked closures (direct, defer, t.Run) should not be flagged: %+v", byFunc["TestInvokedClosures"])
	}
}
