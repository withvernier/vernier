package eval

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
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
	if err := validateMutationSummaryEvidence(r.Mutation, r.Passed); err != nil {
		return err
	}
	if r.Passed {
		if r.DirtyAfterEval {
			return errors.New("eval: отчёт со статусом passed не допускает dirty_after_eval=true")
		}
		for _, c := range r.Checks {
			if !c.Passed || c.ExitCode != 0 {
				return fmt.Errorf("eval: отчёт со статусом passed содержит неуспешную проверку %q", c.Command)
			}
			if err := validatePassedTestFacts(c.FactsV1, c.Command); err != nil {
				return err
			}
		}
		if err := validatePassedTestFacts(r.FactsV1, "report"); err != nil {
			return err
		}
	}
	return nil
}

func validateMutationSummaryEvidence(m *MutationSummary, reportPassed bool) error {
	if m == nil || !m.Enabled {
		return nil
	}
	if math.IsNaN(m.MutationScore) || math.IsInf(m.MutationScore, 0) || m.MutationScore < 0 || m.MutationScore > 1 {
		return fmt.Errorf("eval: некорректный mutation_score %v (ожидается диапазон [0, 1])", m.MutationScore)
	}
	if m.MutantsGenerated < 0 || m.MutantsTotal < 0 || m.MutantsKilled < 0 ||
		m.MutantsSurvived < 0 || m.MutantsTimedOut < 0 || m.MutantsErrored < 0 || m.MutantsSkipped < 0 {
		return errors.New("eval: отрицательные счётчики в блоке mutation не допускаются")
	}
	accounted := m.MutantsKilled + m.MutantsSurvived + m.MutantsTimedOut + m.MutantsErrored
	if m.MutantsTotal != accounted {
		return fmt.Errorf("eval: несогласованные счётчики мутаций (mutants_total=%d != %d)", m.MutantsTotal, accounted)
	}
	if m.MutantsGenerated > 0 && m.MutantsTotal+m.MutantsSkipped != m.MutantsGenerated {
		return fmt.Errorf("eval: несогласованное число мутантов (total=%d + skipped=%d != generated=%d)",
			m.MutantsTotal, m.MutantsSkipped, m.MutantsGenerated)
	}
	if reportPassed && m.Incomplete {
		return errors.New("eval: отчёт со статусом passed не допускает mutation.incomplete=true")
	}
	return nil
}

func validatePassedTestFacts(facts *TestRunFacts, label string) error {
	if facts == nil {
		return nil
	}
	if !facts.RunnerCompleted {
		return fmt.Errorf("eval: отчёт со статусом passed содержит незавершённый прогон тестов (%s: runner_completed=false)", label)
	}
	if facts.TestsRun <= 0 || facts.TestsPassed <= 0 || facts.TestsFailed > 0 {
		return fmt.Errorf("eval: отчёт со статусом passed требует выполненных и пройденных тестов (%s: run=%d passed=%d failed=%d)",
			label, facts.TestsRun, facts.TestsPassed, facts.TestsFailed)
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
		if !r.HeadRun.TestExecuted || !r.HeadRun.TestPassed || r.HeadRun.TestSkipped {
			return errors.New("eval: регрессионный отчёт со статусом passed требует реального прохождения теста на head")
		}
		if !r.BaseRun.TestExecuted || !r.BaseRun.TestFailed || r.BaseRun.TestSkipped {
			return errors.New("eval: регрессионный отчёт со статусом passed требует реального провала теста на base")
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
