package eval

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestEvaluateRegressionRejectsNonProofOutcomes(t *testing.T) {
	t.Run("missing test does not prove fix", assertMissingTestRejected)
	t.Run("skipped test on head or base does not prove fix", assertSkippedTestsRejected)
	t.Run("build error on base does not count as assertion failure", assertBuildErrorRejected)
	t.Run("timeout on base does not prove fix", assertTimeoutRejected)
	t.Run("two passing runs do not prove fix", assertBothPassedRejected)
	t.Run("failing test on head does not prove fix", assertHeadFailedRejected)
	t.Run("read-only mutation during regression test fails evaluation", assertDirtyMutationRejected)
}

func assertMissingTestRejected(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nfunc Val() int { return 1 }\n")
	repo.write("calc/calc_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n")
	baseCommit, _ := repo.commitAll("base")

	repo.write("calc/calc.go", "package calc\n\nfunc Val() int { return 2 }\n")
	headCommit, _ := repo.commitAll("head")

	report, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit,
		Package: "./calc", Test: "TestMissing", Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression returned error: %v", err)
	}
	if report.Passed || report.Verdict != VerdictHeadTestNotFound || report.HeadRun.Outcome != OutcomeTestNotFound || report.BaseRun.Outcome != OutcomeTestNotFound {
		t.Fatalf("expected head_test_not_found rejection, got %+v", report)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func assertSkippedTestsRejected(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nfunc Fixed() bool { return false }\n")
	baseCommit, _ := repo.commitAll("base")

	repo.write("calc/calc.go", "package calc\n\nfunc Fixed() bool { return true }\n")
	repo.write("calc/calc_test.go", `package calc

import "testing"

func TestSkipOnBoth(t *testing.T) {
	t.Skip("skipped everywhere")
}

func TestSkipOnBaseOnly(t *testing.T) {
	if !Fixed() {
		t.Skip("skip on old version")
	}
}
`)
	headCommit, _ := repo.commitAll("head with skipped tests")

	repBoth, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit,
		Package: "./calc", Test: "TestSkipOnBoth", Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression TestSkipOnBoth error: %v", err)
	}
	if repBoth.Passed || repBoth.Verdict != VerdictHeadTestSkipped || repBoth.HeadRun.Outcome != OutcomeTestSkipped {
		t.Fatalf("expected head_test_skipped, got %+v", repBoth)
	}

	repBaseOnly, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit,
		Package: "./calc", Test: "TestSkipOnBaseOnly", Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression TestSkipOnBaseOnly error: %v", err)
	}
	if repBaseOnly.Passed || repBaseOnly.Verdict != VerdictBaseTestSkipped || repBaseOnly.BaseRun.Outcome != OutcomeTestSkipped || repBaseOnly.HeadRun.Outcome != OutcomePassed {
		t.Fatalf("expected base_test_skipped, got %+v", repBaseOnly)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func assertBuildErrorRejected(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nfunc OldAPI() int { return 1 }\n")
	baseCommit, _ := repo.commitAll("base without NewAPI")

	repo.write("calc/calc.go", "package calc\n\nfunc OldAPI() int { return 1 }\nfunc NewAPI() int { return 2 }\n")
	repo.write("calc/calc_test.go", `package calc

import "testing"

func TestNewAPI(t *testing.T) {
	if got := NewAPI(); got != 2 {
		t.Fatalf("got %d, want 2", got)
	}
}
`)
	headCommit, _ := repo.commitAll("head adds NewAPI")

	report, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit,
		Package: "./calc", Test: "TestNewAPI", Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression error: %v", err)
	}
	if report.Passed || report.Verdict != VerdictBaseBuildFailed || report.BaseRun.Outcome != OutcomeBuildFailed || report.HeadRun.Outcome != OutcomePassed {
		t.Fatalf("expected base_build_failed, got %+v", report)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func assertTimeoutRejected(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", `package calc

import "time"

func Work() int {
	time.Sleep(10 * time.Second)
	return 1
}
`)
	baseCommit, _ := repo.commitAll("base hangs")

	repo.write("calc/calc.go", "package calc\n\nfunc Work() int { return 1 }\n")
	repo.write("calc/calc_test.go", `package calc

import "testing"

func TestWorkFast(t *testing.T) {
	if got := Work(); got != 1 {
		t.Fatalf("got %d, want 1", got)
	}
}
`)
	headCommit, _ := repo.commitAll("head fast")

	report, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit,
		Package: "./calc", Test: "TestWorkFast", Timeout: 4 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression timeout error: %v", err)
	}
	if report.Passed || report.Verdict != VerdictBaseTimeout || report.BaseRun.Outcome != OutcomeTimeout || report.HeadRun.Outcome != OutcomePassed {
		t.Fatalf("expected base_timeout rejection, got %+v", report)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func assertBothPassedRejected(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	baseCommit, _ := repo.commitAll("base already works")

	repo.write("calc/calc_test.go", `package calc

import "testing"

func TestAddAlreadyGreen(t *testing.T) {
	if got := Add(2, 2); got != 4 {
		t.Fatalf("got %d, want 4", got)
	}
}
`)
	headCommit, _ := repo.commitAll("head adds always-passing test")

	report, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit,
		Package: "./calc", Test: "TestAddAlreadyGreen", Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression error: %v", err)
	}
	if report.Passed || report.Verdict != VerdictBothPassed || report.BaseRun.Outcome != OutcomePassed || report.HeadRun.Outcome != OutcomePassed {
		t.Fatalf("expected both_passed rejection, got %+v", report)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func assertHeadFailedRejected(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nfunc Val() int { return 0 }\n")
	baseCommit, _ := repo.commitAll("base broken")

	repo.write("calc/calc.go", "package calc\n\nfunc Val() int { return 1 }\n")
	repo.write("calc/calc_test.go", `package calc

import "testing"

func TestStillBroken(t *testing.T) {
	if got := Val(); got != 2 {
		t.Fatalf("got %d, want 2", got)
	}
}
`)
	headCommit, _ := repo.commitAll("head still broken")

	report, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit,
		Package: "./calc", Test: "TestStillBroken", Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression error: %v", err)
	}
	if report.Passed || report.Verdict != VerdictHeadFailed || report.HeadRun.Outcome != OutcomeAssertionFailed {
		t.Fatalf("expected head_failed rejection, got %+v", report)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func assertDirtyMutationRejected(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\n\nfunc Fixed() bool { return false }\n")
	baseCommit, _ := repo.commitAll("base")

	repo.write("calc/calc.go", "package calc\n\nfunc Fixed() bool { return true }\n")
	repo.write("calc/calc_test.go", `package calc

import (
	"os"
	"testing"
)

func TestMutatesWorktree(t *testing.T) {
	_ = os.WriteFile("leaked.txt", []byte("dirty\n"), 0o600)
	if !Fixed() {
		t.Fatal("not fixed")
	}
}
`)
	headCommit, _ := repo.commitAll("head mutates worktree")

	report, err := EvaluateRegression(t.Context(), RegressionRequest{
		RepoDir: repo.dir, BaseRef: baseCommit, HeadRef: headCommit,
		Package: "./calc", Test: "TestMutatesWorktree", Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("EvaluateRegression error: %v", err)
	}
	if report.Passed || report.Verdict != VerdictDirtyAfterEval || !report.HeadRun.DirtyAfterEval || !report.BaseRun.DirtyAfterEval {
		t.Fatalf("expected dirty_after_eval rejection, got %+v", report)
	}
	assertNoLingeringWorktrees(t, repo.dir)
}

func TestGoRegressionDistinguishesPanicsFromAssertions(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc.go", "package calc\nfunc Value() int { panic(\"not initialized\") }\n")
	repo.write("calc/calc_test.go", `package calc

import (
	"fmt"
	"testing"
)

func TestValue(t *testing.T) {
	if Value() != 1 {
		t.Error("expected 1")
	}
}

func TestLog(t *testing.T) {
	fmt.Println("panic: example from application logs")
	if !Ready {
		t.Error("expected ready")
	}
}
`)
	repo.write("calc/state.go", "package calc\nconst Ready = false\n")
	base, _ := repo.commitAll("panic before assertion")
	repo.write("calc/calc.go", "package calc\nfunc Value() int { return 1 }\n")
	repo.write("calc/state.go", "package calc\nconst Ready = true\n")
	head, _ := repo.commitAll("initialized")
	for _, tc := range []struct {
		test    string
		base    RegressionOutcome
		verdict RegressionVerdict
	}{
		{"TestValue", OutcomePanic, VerdictBasePanic},
		{"TestLog", OutcomeAssertionFailed, VerdictConfirmed},
	} {
		t.Run(tc.test, func(t *testing.T) {
			report, err := EvaluateRegression(t.Context(), RegressionRequest{
				RepoDir: repo.dir, BaseRef: base, HeadRef: head,
				Package: "./calc", Test: tc.test, Timeout: 30 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			if report.BaseRun.ExitCode != 1 || report.BaseRun.Outcome != tc.base ||
				report.HeadRun.Outcome != OutcomePassed || report.Verdict != tc.verdict ||
				report.Passed != (tc.verdict == VerdictConfirmed) {
				t.Fatalf("base=%+v head=%+v verdict=%s passed=%t", report.BaseRun, report.HeadRun, report.Verdict, report.Passed)
			}
		})
	}
}

func TestGoRegressionRequiresFailingSubtestsOnHead(t *testing.T) {
	repo := newGoFixtureRepo(t)
	repo.write("calc/calc_test.go", `package calc

import (
	"strconv"
	"testing"
)

func TestAbs(t *testing.T) {
	t.Run("numbers", func(t *testing.T) {
		for _, n := range Samples {
			t.Run(strconv.Itoa(n), func(t *testing.T) {
				if Abs(n) < 0 { t.Error("negative result") }
			})
		}
	})
}

func TestMixed(t *testing.T) {
	t.Run("setup", func(t *testing.T) {
		if Abs(-1) < 0 { t.Skip("not ready") }
	})
	t.Run("value", func(t *testing.T) {
		if Abs(-1) < 0 { t.Error("negative result") }
	})
}
`)
	const samples = "package calc\nvar Samples = []int{0,-1,-2}\n"
	repo.write("calc/calc.go", samples+"func Abs(n int) int { return n }\n")
	base, _ := repo.commitAll("two failing cases")
	repo.write("calc/calc.go", "package calc\nvar Samples = []int{0,-1}\nfunc Abs(n int) int { if n == -1 { return 1 }; return n }\n")
	missing, _ := repo.commitAll("fix one case and drop the other")
	repo.write("calc/calc.go", samples+"func Abs(n int) int { if n < 0 { return -n }; return n }\n")
	fixed, _ := repo.commitAll("fix both cases")
	for _, tc := range []struct {
		name, test, head string
		want             RegressionVerdict
	}{
		{"missing nested case", "TestAbs", missing, VerdictHeadTestNotFound},
		{"missing exact case", "TestAbs/numbers/-2", missing, VerdictHeadTestNotFound},
		{"mixed skip and failure", "TestMixed", fixed, VerdictBaseTestSkipped},
		{"all failures fixed", "TestAbs", fixed, VerdictConfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, err := EvaluateRegression(t.Context(), RegressionRequest{
				RepoDir: repo.dir, BaseRef: base, HeadRef: tc.head, Package: "./calc", Test: tc.test,
			})
			if err != nil {
				t.Fatal(err)
			}
			if report.Verdict != tc.want || report.Passed != (tc.want == VerdictConfirmed) || !report.BaseRun.TestFailed {
				t.Fatalf("want %s, got %+v", tc.want, report)
			}
			if tc.test == "TestAbs" && tc.head == missing && !strings.Contains(report.FailureReason, "TestAbs/numbers/-2") {
				t.Fatalf("missing subtest not identified: %s", report.FailureReason)
			}
			if report.Passed {
				assertSubtestEvidenceRoundTrip(t, report)
			}
		})
	}
}

func assertSubtestEvidenceRoundTrip(t *testing.T, report RegressionReport) {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var saved RegressionReport
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.BaseRun.SubtestSHA256 == "" || saved.BaseRun.SubtestSHA256 != saved.HeadRun.SubtestSHA256 || ValidateRegressionEvidence(saved) != nil {
		t.Fatal("lost matching subtests after JSON round trip")
	}
	saved.HeadRun.SubtestSHA256 = ""
	if ComputeRegressionEvidenceSHA256(saved) == report.EvidenceSHA256 {
		t.Fatal("subtest evidence was not bound to the report")
	}
	saved.EvidenceSHA256 = ComputeRegressionEvidenceSHA256(saved)
	saved.ScenarioReport = FormatScenarioReport(saved)
	if ValidateRegressionEvidence(saved) == nil {
		t.Fatal("accepted confirmed report without matching subtests")
	}
}

func TestGoRegressionRequiresCompleteParentEvent(t *testing.T) {
	// A partial stream might omit later failing cases.
	stream := `{"Action":"run","Test":"TestAbs"}
{"Action":"fail","Test":"TestAbs/first"}
`
	got := parseGoTestRun([]byte(stream), "", "go test", "TestAbs", 1, 0, false, nil)
	if got.Outcome != OutcomeSetupFailed {
		t.Fatalf("incomplete test: %+v", got)
	}
}
