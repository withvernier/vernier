package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RegressionOutcome classifies the outcome of running one named test on a single Git tree.
type RegressionOutcome string

const (
	OutcomePassed          RegressionOutcome = "passed"
	OutcomeAssertionFailed RegressionOutcome = "assertion_failed"
	OutcomeTestNotFound    RegressionOutcome = "test_not_found"
	OutcomeTestSkipped     RegressionOutcome = "test_skipped"
	OutcomeBuildFailed     RegressionOutcome = "build_failed"
	OutcomeTimeout         RegressionOutcome = "timeout"
	OutcomePanic           RegressionOutcome = "panic"
	OutcomeSetupFailed     RegressionOutcome = "setup_failed"
)

// RegressionVerdict classifies the two-version regression comparison result.
type RegressionVerdict string

const (
	VerdictConfirmed        RegressionVerdict = "confirmed"
	VerdictBothPassed       RegressionVerdict = "both_passed"
	VerdictBaseTestNotFound RegressionVerdict = "base_test_not_found"
	VerdictHeadTestNotFound RegressionVerdict = "head_test_not_found"
	VerdictBaseTestSkipped  RegressionVerdict = "base_test_skipped"
	VerdictHeadTestSkipped  RegressionVerdict = "head_test_skipped"
	VerdictBaseBuildFailed  RegressionVerdict = "base_build_failed"
	VerdictHeadBuildFailed  RegressionVerdict = "head_build_failed"
	VerdictBaseTimeout      RegressionVerdict = "base_timeout"
	VerdictHeadTimeout      RegressionVerdict = "head_timeout"
	VerdictHeadFailed       RegressionVerdict = "head_failed"
	VerdictBasePanic        RegressionVerdict = "base_panic"
	VerdictBaseSetupFailed  RegressionVerdict = "base_setup_failed"
	VerdictDirtyAfterEval   RegressionVerdict = "dirty_after_eval"
)

// RegressionRequest configures an isolated two-version regression evaluation.
type RegressionRequest struct {
	Runner  string        `json:"runner,omitempty"`
	Command string        `json:"command,omitempty"`
	RepoDir string        `json:"repo_dir,omitempty"`
	BaseRef string        `json:"base_ref"`
	HeadRef string        `json:"head_ref,omitempty"`
	Package string        `json:"package"`
	Test    string        `json:"test"`
	Timeout time.Duration `json:"timeout,omitempty"`
}

// VersionRef pins a Git ref to exact commit and tree SHAs.
type VersionRef struct {
	Ref       string `json:"ref"`
	CommitSHA string `json:"commit_sha"`
	TreeSHA   string `json:"tree_sha"`
}

// RegressionRunResult captures one isolated test execution on a single Git tree.
type RegressionRunResult struct {
	Outcome        RegressionOutcome `json:"outcome"`
	Command        string            `json:"command"`
	ExitCode       int               `json:"exit_code"`
	Passed         bool              `json:"passed"`
	TestExecuted   bool              `json:"test_executed"`
	TestPassed     bool              `json:"test_passed"`
	TestFailed     bool              `json:"test_failed"`
	TestSkipped    bool              `json:"test_skipped"`
	SubtestSHA256  string            `json:"subtest_sha256,omitempty"`
	DurationMS     int64             `json:"duration_ms"`
	DirtyAfterEval bool              `json:"dirty_after_eval"`
	DirtyFiles     []string          `json:"dirty_files,omitempty"`
	Output         string            `json:"output,omitempty"`
	subtests       map[string]string
}

// RegressionReport is the structured two-version regression evidence returned by EvaluateRegression.
type RegressionReport struct {
	Bootstrap          string              `json:"bootstrap,omitempty"`
	Facts              *RunFacts           `json:"facts,omitempty"`
	Mode               string              `json:"mode"`
	Base               VersionRef          `json:"base"`
	Head               VersionRef          `json:"head"`
	Package            string              `json:"package"`
	Test               string              `json:"test"`
	TestID             string              `json:"test_id"`
	TestFiles          []string            `json:"test_files,omitempty"`
	TestSHA256         string              `json:"test_sha256"`
	TestOverlayApplied bool                `json:"test_overlay_applied"`
	BaseRun            RegressionRunResult `json:"base_run"`
	HeadRun            RegressionRunResult `json:"head_run"`
	Passed             bool                `json:"passed"`
	Verdict            RegressionVerdict   `json:"verdict"`
	FailureReason      string              `json:"failure_reason,omitempty"`
	EvidenceSHA256     string              `json:"evidence_sha256"`
	ScenarioReport     string              `json:"scenario_report"`
}

// EvaluateRegression runs the exact same named test on two isolated detached
// worktrees (BaseRef and HeadRef), overlaying package test files from HeadRef
// onto BaseRef when needed, verifying read-only invariants on both trees, and
// confirming that BaseRef fails with an assertion error while HeadRef passes.
func EvaluateRegression(ctx context.Context, req RegressionRequest) (RegressionReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	absDir, baseRef, headRef, relPkg, goPkg, testName, runPattern, timeout, err := validateRegressionRequest(req)
	if err != nil {
		return RegressionReport{}, err
	}

	repoRoot, err := resolveTopLevel(ctx, absDir)
	if err != nil {
		return RegressionReport{}, err
	}

	baseVer, err := resolveVersionRef(ctx, repoRoot, baseRef)
	if err != nil {
		return RegressionReport{}, fmt.Errorf("eval: resolve base ref %q: %w", baseRef, err)
	}
	headVer, err := resolveVersionRef(ctx, repoRoot, headRef)
	if err != nil {
		return RegressionReport{}, fmt.Errorf("eval: resolve head ref %q: %w", headRef, err)
	}

	headWT, cleanupHead, err := createDetachedWorktree(ctx, repoRoot, headVer.CommitSHA, "ctx-eval-head-*")
	if err != nil {
		return RegressionReport{}, err
	}
	defer cleanupHead()

	baseWT, cleanupBase, err := createDetachedWorktree(ctx, repoRoot, baseVer.CommitSHA, "ctx-eval-base-*")
	if err != nil {
		return RegressionReport{}, err
	}
	defer cleanupBase()

	prepare, run := prepareRegressionTests, runGoRegressionTest
	if req.Runner != "" && req.Runner != "go" {
		prepare, run = req.prepareFile, req.runJUnit
	}
	testFiles, testSHA256, overlayState, err := prepare(headWT, baseWT, relPkg, goPkg, testName)
	if err != nil {
		return RegressionReport{}, err
	}

	// Resolve the pinned policy before starting the shared setup and execution budget.
	plan, err := resolveBootstrap(ctx, repoRoot, baseVer.CommitSHA)
	if err != nil {
		return RegressionReport{}, err
	}
	evalCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	boot, err := plan.prepare(evalCtx, req.Runner, headWT, baseWT)
	if err != nil {
		return RegressionReport{}, err
	}
	defer boot.clean()
	cmdEnv, cleanupGoTmpDir, err := prepareEvalCommandEnv(os.Environ())
	if err != nil {
		return RegressionReport{}, err
	}
	defer cleanupGoTmpDir()

	headRun, err := run(evalCtx, ctx, headWT, cmdEnv, goPkg, testName, runPattern)
	if err != nil {
		return RegressionReport{}, err
	}
	baseRun, err := run(evalCtx, ctx, baseWT, cmdEnv, goPkg, testName, runPattern)
	if err != nil {
		return RegressionReport{}, err
	}
	boot.clean()
	headRun.DirtyAfterEval, headRun.DirtyFiles = verifyReadOnlyInvariant(headWT, headVer.TreeSHA)
	if headRun.DirtyAfterEval {
		headRun.Passed = false
	}

	baseRun.DirtyAfterEval, baseRun.DirtyFiles = verifyOverlayReadOnlyInvariant(baseWT, baseVer.TreeSHA, overlayState)
	if baseRun.DirtyAfterEval {
		baseRun.Passed = false
	}

	missing := bindRegressionSubtests(&baseRun, &headRun)
	passed, verdict, reason := classifyRegressionVerdict(baseRun, headRun)
	if verdict == VerdictHeadTestNotFound && missing != "" {
		reason = fmt.Sprintf("нет успешного прогона подтеста %q на проверяемом результате (head)", missing)
	}
	testID := goPkg + "#" + testName
	if req.Runner != "" && req.Runner != "go" {
		testID = req.Runner + ":" + testID
	}
	report := RegressionReport{
		Bootstrap:          boot.profile,
		Facts:              observeRun(cmdEnv, baseRun.Command, headRun.Command),
		Mode:               "regression",
		Base:               baseVer,
		Head:               headVer,
		Package:            goPkg,
		Test:               testName,
		TestID:             testID,
		TestFiles:          testFiles,
		TestSHA256:         testSHA256,
		TestOverlayApplied: overlayState.applied,
		BaseRun:            baseRun,
		HeadRun:            headRun,
		Passed:             passed,
		Verdict:            verdict,
		FailureReason:      reason,
	}
	report.EvidenceSHA256 = ComputeRegressionEvidenceSHA256(report)
	report.ScenarioReport = FormatScenarioReport(report)
	if err := ValidateRegressionEvidence(report); err != nil {
		return RegressionReport{}, err
	}
	return report, nil
}

func resolveVersionRef(ctx context.Context, repoRoot, ref string) (VersionRef, error) {
	commitSHA, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return VersionRef{}, fmt.Errorf("commit lookup failed: %w", err)
	}
	treeSHA, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", ref+"^{tree}")
	if err != nil {
		return VersionRef{}, fmt.Errorf("tree lookup failed: %w", err)
	}
	return VersionRef{
		Ref:       ref,
		CommitSHA: commitSHA,
		TreeSHA:   treeSHA,
	}, nil
}

func createDetachedWorktree(ctx context.Context, repoRoot, commitSHA, prefix string) (string, func(), error) {
	tmpDir, err := os.MkdirTemp("", prefix)
	if err != nil {
		return "", func() {}, fmt.Errorf("eval: create temp worktree dir: %w", err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(tmpDir); evalErr == nil {
		tmpDir = resolved
	}

	cleanup := func() {
		// An interrupted add may register and lock the tree before writing
		// its .git file. Remove our temporary directory first so Git can
		// unregister that exact missing path without validating a partial checkout.
		_ = os.RemoveAll(tmpDir)
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = gitRaw(cleanupCtx, repoRoot, "worktree", "remove", "--force", "--force", "--", tmpDir)
	}

	if out, addErr := gitCombined(ctx, repoRoot, "worktree", "add", "--detach", tmpDir, commitSHA); addErr != nil {
		cleanup()
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", func() {}, fmt.Errorf("eval: regression evaluation cancelled: %w", ctx.Err())
		}
		return "", func() {}, fmt.Errorf("eval: create detached worktree: %w (%s)", addErr, strings.TrimSpace(string(out)))
	}
	return tmpDir, cleanup, nil
}

func classifyRegressionVerdict(baseRun, headRun RegressionRunResult) (bool, RegressionVerdict, string) {
	if headRun.DirtyAfterEval || baseRun.DirtyAfterEval {
		return false, VerdictDirtyAfterEval, fmt.Sprintf(
			"нарушен инвариант read-only (base_dirty=%t, head_dirty=%t)",
			baseRun.DirtyAfterEval, headRun.DirtyAfterEval,
		)
	}

	switch headRun.Outcome {
	case OutcomePassed:
		// Head passed cleanly; now base must have reproduced an assertion failure.
	case OutcomeTestNotFound:
		return false, VerdictHeadTestNotFound, "целевой тест не найден на проверяемом результате (head)"
	case OutcomeTestSkipped:
		return false, VerdictHeadTestSkipped, "целевой тест пропущен (t.Skip) на проверяемом результате (head)"
	case OutcomeBuildFailed:
		return false, VerdictHeadBuildFailed, "ошибка сборки пакета на проверяемом результате (head)"
	case OutcomeTimeout:
		return false, VerdictHeadTimeout, "превышен таймаут выполнения теста на проверяемом результате (head)"
	default:
		return false, VerdictHeadFailed, fmt.Sprintf("тест не прошёл на проверяемом результате (head outcome=%s)", headRun.Outcome)
	}

	switch baseRun.Outcome {
	case OutcomeAssertionFailed:
		return classifyRegressionSubtests(baseRun, headRun)
	case OutcomePassed:
		return false, VerdictBothPassed, "тест прошёл и на базе, и на результате: дефект на базе не воспроизведён"
	case OutcomeTestNotFound:
		return false, VerdictBaseTestNotFound, "целевой тест не найден на базовой версии (base)"
	case OutcomeTestSkipped:
		return false, VerdictBaseTestSkipped, "целевой тест пропущен (t.Skip) на базовой версии (base)"
	case OutcomeBuildFailed:
		return false, VerdictBaseBuildFailed, "ошибка сборки на базовой версии (base): сборка не подтверждает воспроизведение дефекта"
	case OutcomeTimeout:
		return false, VerdictBaseTimeout, "превышен таймаут выполнения теста на базовой версии (base)"
	case OutcomePanic:
		return false, VerdictBasePanic, "аварийная паника на базовой версии (base) вместо ожидаемой ошибки утверждения"
	default:
		return false, VerdictBaseSetupFailed, fmt.Sprintf("сбой окружения или запуска на базовой версии (base outcome=%s)", baseRun.Outcome)
	}
}
