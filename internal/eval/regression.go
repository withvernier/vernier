package eval

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	gitSHAPattern         = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	sha256HexPattern      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	evidenceTokenPattern  = regexp.MustCompile(`(?:^|[\s(,;])evidence_sha256=([^\s),;]*)`)
	testSHA256Pattern     = regexp.MustCompile(`(?:^|\s)test_sha256=([0-9a-f]{64})(?:\s|$)`)
	regressionBasePattern = regexp.MustCompile(`(?:^|\s)base=([0-9a-f]{40}(?:[0-9a-f]{24})?)\(tree:([0-9a-f]{40}(?:[0-9a-f]{24})?),([a-z_]+)\)`)
	regressionHeadPattern = regexp.MustCompile(`(?:^|\s)head=([0-9a-f]{40}(?:[0-9a-f]{24})?)\(tree:([0-9a-f]{40}(?:[0-9a-f]{24})?),([a-z_]+)\)`)
	evalCommitPattern     = regexp.MustCompile(`(?:^|\s)commit=([0-9a-f]{40}(?:[0-9a-f]{24})?)(?:\s|$)`)
	evalTreePattern       = regexp.MustCompile(`(?:^|\s)tree=([0-9a-f]{40}(?:[0-9a-f]{24})?)(?:\s|$)`)
	evalChecksPattern     = regexp.MustCompile(`(?:^|\s)checks=([1-9][0-9]*)(?:\s|$)`)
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
	cmdEnv := cleanCommandEnv(os.Environ())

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

type canonicalRegressionRun struct {
	Outcome        RegressionOutcome `json:"outcome"`
	ExitCode       int               `json:"exit_code"`
	Passed         bool              `json:"passed"`
	TestExecuted   bool              `json:"test_executed"`
	TestPassed     bool              `json:"test_passed"`
	TestFailed     bool              `json:"test_failed"`
	TestSkipped    bool              `json:"test_skipped"`
	SubtestSHA256  string            `json:"subtest_sha256,omitempty"`
	DirtyAfterEval bool              `json:"dirty_after_eval"`
	DirtyFiles     []string          `json:"dirty_files,omitempty"`
}

type canonicalRegressionEvidence struct {
	Bootstrap          string                 `json:"bootstrap,omitempty"`
	Mode               string                 `json:"mode"`
	BaseCommitSHA      string                 `json:"base_commit_sha"`
	BaseTreeSHA        string                 `json:"base_tree_sha"`
	HeadCommitSHA      string                 `json:"head_commit_sha"`
	HeadTreeSHA        string                 `json:"head_tree_sha"`
	Package            string                 `json:"package"`
	Test               string                 `json:"test"`
	TestID             string                 `json:"test_id"`
	TestFiles          []string               `json:"test_files,omitempty"`
	TestSHA256         string                 `json:"test_sha256"`
	TestOverlayApplied bool                   `json:"test_overlay_applied"`
	BaseRun            canonicalRegressionRun `json:"base_run"`
	HeadRun            canonicalRegressionRun `json:"head_run"`
	Passed             bool                   `json:"passed"`
	Verdict            RegressionVerdict      `json:"verdict"`
}

// ComputeRegressionEvidenceSHA256 returns a deterministic lowercase hex SHA-256
// digest binding both Git trees, the test fingerprint, both outcomes, and verdict.
func ComputeRegressionEvidenceSHA256(r RegressionReport) string {
	return bindFacts(r.payloadDigest(), r.Facts)
}

func (r RegressionReport) payloadDigest() string {
	payload := canonicalRegressionEvidence{
		Bootstrap:          r.Bootstrap,
		Mode:               "regression",
		BaseCommitSHA:      r.Base.CommitSHA,
		BaseTreeSHA:        r.Base.TreeSHA,
		HeadCommitSHA:      r.Head.CommitSHA,
		HeadTreeSHA:        r.Head.TreeSHA,
		Package:            r.Package,
		Test:               r.Test,
		TestID:             r.TestID,
		TestFiles:          r.TestFiles,
		TestSHA256:         r.TestSHA256,
		TestOverlayApplied: r.TestOverlayApplied,
		BaseRun: canonicalRegressionRun{
			Outcome:        r.BaseRun.Outcome,
			ExitCode:       r.BaseRun.ExitCode,
			Passed:         r.BaseRun.Passed,
			TestExecuted:   r.BaseRun.TestExecuted,
			TestPassed:     r.BaseRun.TestPassed,
			TestFailed:     r.BaseRun.TestFailed,
			TestSkipped:    r.BaseRun.TestSkipped,
			SubtestSHA256:  r.BaseRun.SubtestSHA256,
			DirtyAfterEval: r.BaseRun.DirtyAfterEval,
			DirtyFiles:     r.BaseRun.DirtyFiles,
		},
		HeadRun: canonicalRegressionRun{
			Outcome:        r.HeadRun.Outcome,
			ExitCode:       r.HeadRun.ExitCode,
			Passed:         r.HeadRun.Passed,
			TestExecuted:   r.HeadRun.TestExecuted,
			TestPassed:     r.HeadRun.TestPassed,
			TestFailed:     r.HeadRun.TestFailed,
			TestSkipped:    r.HeadRun.TestSkipped,
			SubtestSHA256:  r.HeadRun.SubtestSHA256,
			DirtyAfterEval: r.HeadRun.DirtyAfterEval,
			DirtyFiles:     r.HeadRun.DirtyFiles,
		},
		Passed:  r.Passed,
		Verdict: r.Verdict,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum)
}

// FormatScenarioReport formats a concise, bounded summary string suitable for
// ScenarioEvidence.Report during vrn agent submit -evidence.
func FormatScenarioReport(r RegressionReport) string {
	var b strings.Builder
	fmt.Fprintf(&b,
		"regression=%s test=%s test_sha256=%s base=%s(tree:%s,%s) head=%s(tree:%s,%s) overlay=%t evidence_sha256=%s",
		r.Verdict,
		r.TestID,
		r.TestSHA256,
		r.Base.CommitSHA,
		r.Base.TreeSHA,
		r.BaseRun.Outcome,
		r.Head.CommitSHA,
		r.Head.TreeSHA,
		r.HeadRun.Outcome,
		r.TestOverlayApplied,
		r.EvidenceSHA256,
	)
	if r.FailureReason != "" {
		b.WriteString(" reason=")
		b.WriteString(r.FailureReason)
	}
	if r.Passed && r.Facts != nil {
		b.WriteString(r.Facts.token(r.payloadDigest()))
	}
	out := b.String()
	const maxRunes = 3900
	if utf8.RuneCountInString(out) > maxRunes {
		runes := []rune(out)
		out = string(runes[:maxRunes])
	}
	return out
}

// ValidateReportEvidence verifies that an isolated eval.Report carries non-empty
// commit/tree SHAs, authentic evidence_sha256, and consistent pass/read-only state.
func ValidateReportEvidence(r Report) error {
	if !gitSHAPattern.MatchString(r.CommitSHA) {
		return fmt.Errorf("eval: некорректный или пустой commit_sha %q", r.CommitSHA)
	}
	if !gitSHAPattern.MatchString(r.TreeSHA) {
		return fmt.Errorf("eval: некорректный или пустой tree_sha %q", r.TreeSHA)
	}
	if len(r.Checks) == 0 {
		return errors.New("eval: отчёт изолированного прогона не содержит выполненных проверок")
	}
	if !sha256HexPattern.MatchString(r.EvidenceSHA256) {
		return fmt.Errorf("eval: отсутствует или некорректен evidence_sha256 %q", r.EvidenceSHA256)
	}
	if want := ComputeEvidenceSHA256(r); r.EvidenceSHA256 != want {
		return fmt.Errorf("eval: evidence_sha256 %q не совпадает с каноническим хешем отчёта %q", r.EvidenceSHA256, want)
	}
	if r.Passed {
		if r.DirtyAfterEval {
			return errors.New("eval: отчёт со статусом passed не допускает dirty_after_eval=true")
		}
		for _, c := range r.Checks {
			if !c.Passed || c.ExitCode != 0 {
				return fmt.Errorf("eval: отчёт со статусом passed содержит неуспешную проверку %q", c.Command)
			}
		}
	}
	return nil
}

// ValidateRegressionEvidence verifies that an isolated eval.RegressionReport carries
// non-empty base/head commit and tree SHAs, authentic evidence_sha256, and consistent verdict.
func ValidateRegressionEvidence(r RegressionReport) error {
	if r.Mode != "regression" {
		return fmt.Errorf("eval: некорректный режим регрессионного отчёта %q", r.Mode)
	}
	if !gitSHAPattern.MatchString(r.Base.CommitSHA) || !gitSHAPattern.MatchString(r.Base.TreeSHA) {
		return errors.New("eval: в регрессионном отчёте отсутствуют или некорректны base commit_sha/tree_sha")
	}
	if !gitSHAPattern.MatchString(r.Head.CommitSHA) || !gitSHAPattern.MatchString(r.Head.TreeSHA) {
		return errors.New("eval: в регрессионном отчёте отсутствуют или некорректны head commit_sha/tree_sha")
	}
	if strings.TrimSpace(r.TestID) == "" || !sha256HexPattern.MatchString(r.TestSHA256) {
		return errors.New("eval: в регрессионном отчёте отсутствует test_id или корректный test_sha256")
	}
	if !sha256HexPattern.MatchString(r.EvidenceSHA256) {
		return fmt.Errorf("eval: отсутствует или некорректен evidence_sha256 %q", r.EvidenceSHA256)
	}
	if want := ComputeRegressionEvidenceSHA256(r); r.EvidenceSHA256 != want {
		return fmt.Errorf("eval: evidence_sha256 %q не совпадает с каноническим хешем регрессионного отчёта %q", r.EvidenceSHA256, want)
	}
	digest, err := extractSingleEvidenceSHA256(r.ScenarioReport)
	if err != nil || digest != r.EvidenceSHA256 {
		return errors.New("eval: scenario_report не содержит согласованный evidence_sha256")
	}
	if r.Passed {
		if ok, _, _ := classifyRegressionVerdict(r.BaseRun, r.HeadRun); !ok || r.Verdict != VerdictConfirmed {
			return fmt.Errorf("eval: несогласованный статус passed в регрессионном отчёте (verdict=%s)", r.Verdict)
		}
		if _, err := ValidateIsolatedScenarioReport(r.ScenarioReport, r.Head.CommitSHA, r.Head.TreeSHA); err != nil {
			return err
		}
	}
	return nil
}

// ValidateIsolatedScenarioReport verifies fail-closed that a scenario report string for a
// code part was produced by an isolated passing evaluation run bound to commitSHA and treeSHA
// with a valid 64-hex evidence_sha256 digest.
func ValidateIsolatedScenarioReport(report, commitSHA, treeSHA string) (string, error) {
	commitSHA = strings.TrimSpace(commitSHA)
	treeSHA = strings.TrimSpace(treeSHA)
	if !gitSHAPattern.MatchString(commitSHA) {
		return "", fmt.Errorf("eval: для кодовой части требуется корректный commit_sha, получено %q", commitSHA)
	}
	if !gitSHAPattern.MatchString(treeSHA) {
		return "", fmt.Errorf("eval: для кодовой части требуется корректный tree_sha, получено %q", treeSHA)
	}
	trimmed := strings.TrimSpace(report)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", errors.New("eval: для кодовой части требуется однострочный отчёт изолированного прогона с evidence_sha256")
	}
	digest, err := extractSingleEvidenceSHA256(trimmed)
	if err != nil {
		return "", err
	}
	if _, err := ObservedDigest(trimmed); err != nil {
		return "", err
	}
	switch {
	case strings.HasPrefix(trimmed, "regression="):
		if !strings.HasPrefix(trimmed, "regression=confirmed ") {
			return "", errors.New("eval: регрессионный отчёт изолированного прогона должен иметь вердикт confirmed")
		}
		if !testSHA256Pattern.MatchString(trimmed) {
			return "", errors.New("eval: в регрессионном отчёте изолированного прогона отсутствует корректный test_sha256")
		}
		baseMatch := regressionBasePattern.FindStringSubmatch(trimmed)
		if len(baseMatch) != 4 || baseMatch[3] != string(OutcomeAssertionFailed) {
			return "", errors.New("eval: в регрессионном отчёте изолированного прогона отсутствует подтверждённый провал на базе")
		}
		headMatch := regressionHeadPattern.FindStringSubmatch(trimmed)
		if len(headMatch) != 4 {
			return "", errors.New("eval: в регрессионном отчёте изолированного прогона отсутствует блок head(commit/tree)")
		}
		if headMatch[1] != commitSHA || headMatch[2] != treeSHA || headMatch[3] != string(OutcomePassed) {
			return "", fmt.Errorf("eval: регрессионный отчёт привязан к %s(tree:%s,%s), ожидалось %s(tree:%s,passed)",
				headMatch[1], headMatch[2], headMatch[3], commitSHA, treeSHA)
		}
		return digest, nil
	case strings.HasPrefix(trimmed, "eval="):
		if !strings.HasPrefix(trimmed, "eval=passed ") {
			return "", errors.New("eval: отчёт изолированного прогона должен иметь статус eval=passed")
		}
		if !strings.Contains(trimmed, " dirty=false ") || !evalChecksPattern.MatchString(trimmed) {
			return "", errors.New("eval: отчёт изолированного прогона должен подтверждать dirty=false и ненулевое число проверок")
		}
		cMatch := evalCommitPattern.FindStringSubmatch(trimmed)
		tMatch := evalTreePattern.FindStringSubmatch(trimmed)
		if len(cMatch) != 2 || len(tMatch) != 2 {
			return "", errors.New("eval: в отчёте изолированного прогона отсутствуют commit и tree")
		}
		if cMatch[1] != commitSHA || tMatch[1] != treeSHA {
			return "", fmt.Errorf("eval: отчёт изолированного прогона привязан к %s(tree:%s), ожидалось %s(tree:%s)",
				cMatch[1], tMatch[1], commitSHA, treeSHA)
		}
		return digest, nil
	default:
		return "", errors.New("eval: для кодовой части принимается только отчёт изолированного прогона (eval=passed или regression=confirmed) с evidence_sha256")
	}
}

func extractSingleEvidenceSHA256(report string) (string, error) {
	matches := evidenceTokenPattern.FindAllStringSubmatch(report, -1)
	if len(matches) == 0 {
		return "", errors.New("eval: в отчёте изолированного прогона отсутствует хеш evidence_sha256")
	}
	digest := ""
	for _, m := range matches {
		val := m[1]
		if !sha256HexPattern.MatchString(val) {
			return "", fmt.Errorf("eval: некорректный хеш evidence_sha256 %q", val)
		}
		if digest != "" && digest != val {
			return "", errors.New("eval: противоречивые значения evidence_sha256 в отчёте изолированного прогона")
		}
		digest = val
	}
	return digest, nil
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
