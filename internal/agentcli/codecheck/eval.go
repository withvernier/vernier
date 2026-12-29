package codecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/eval"
	"vernier/internal/openspec"
)

type EvalCmdList []string

func (l *EvalCmdList) String() string {
	return strings.Join(*l, "; ")
}

func (l *EvalCmdList) Set(value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return errors.New("пустая команда -cmd не допускается")
	}
	*l = append(*l, trimmed)
	return nil
}

type EvalCLIReport struct {
	eval.Report
	ScenarioEvidence *openspec.ScenarioEvidence  `json:"scenario_evidence,omitempty"`
	Evidence         []openspec.ScenarioEvidence `json:"evidence,omitempty"`
	OutcomeRecorded  bool                        `json:"outcome_recorded,omitempty"`
	OutcomeError     string                      `json:"outcome_error,omitempty"`
	ArtifactRecorded bool                        `json:"artifact_recorded,omitempty"`
}

type RegressionCLIReport struct {
	eval.RegressionReport
	ScenarioEvidence *openspec.ScenarioEvidence  `json:"scenario_evidence,omitempty"`
	Evidence         []openspec.ScenarioEvidence `json:"evidence,omitempty"`
	OutcomeRecorded  bool                        `json:"outcome_recorded,omitempty"`
	OutcomeError     string                      `json:"outcome_error,omitempty"`
	ArtifactRecorded bool                        `json:"artifact_recorded,omitempty"`
}

const (
	// DefaultEvaluateTimeout is the default execution timeout for vrn agent evaluate.
	DefaultEvaluateTimeout = eval.DefaultTimeout
	// EvalCmdTimeoutHeadroom is added on top of an embedded -cmd timeout when auto-extending the default timeout.
	EvalCmdTimeoutHeadroom = 30 * time.Second
	// MaxAutoEvaluateTimeout caps automatic timeout extension derived from -cmd arguments.
	MaxAutoEvaluateTimeout = 1 * time.Hour
)

const evaluateUsage = `использование:
  vrn agent evaluate [-ref HEAD] [-dir DIR] [-timeout 5m] [-compare-base [-base BASE]] [-mutate [-mutate-base REF] [-mutate-max 16] [-mutate-min-score 0]] [-scenario NAME ...] -cmd "<cmd>" [-cmd ...]
  vrn agent evaluate -base BASE [-ref HEAD] [-dir DIR] [-timeout 5m] -pkg PKG -test TEST [-runner go|bun|junit] [-scenario NAME ...]`

type EvaluateOptions struct {
	Ref             string
	Dir             string
	Timeout         time.Duration
	TimeoutExplicit bool
	Base            string
	CompareBase     bool
	Mutate          bool
	MutateBase      string
	MutateMax       int
	MutateMinScore  float64
	Runner          string
	Pkg             string
	Test            string
	Scenario        string
	Scenarios       []string
	Cmds            []string
	HasRunTrap      bool
	ExtraArgs       []string
}

// ResolveEvaluateTimeout computes the effective evaluation timeout.
// An explicitly supplied -timeout always takes precedence over both DefaultEvaluateTimeout
// and any -timeout/--timeout flag embedded inside -cmd.
func ResolveEvaluateTimeout(timeout time.Duration, explicit bool, cmds []string) (time.Duration, error) {
	if explicit {
		if timeout <= 0 {
			return 0, errors.New("параметр -timeout должен быть больше 0")
		}
		return timeout, nil
	}
	if timeout < 0 {
		return 0, errors.New("параметр -timeout должен быть больше 0")
	}
	if timeout == 0 {
		timeout = DefaultEvaluateTimeout
	}
	if cmdTimeout := ExtractMaxCmdTimeout(cmds); cmdTimeout > timeout {
		extended := cmdTimeout + EvalCmdTimeoutHeadroom
		if extended > MaxAutoEvaluateTimeout {
			extended = MaxAutoEvaluateTimeout
		}
		if extended > timeout {
			timeout = extended
		}
	}
	return timeout, nil
}

// ExtractMaxCmdTimeout returns the largest positive Go-duration -timeout/--timeout flag
// embedded in the given command strings, or 0 if none is found.
func ExtractMaxCmdTimeout(cmds []string) time.Duration {
	var best time.Duration
	for _, cmd := range cmds {
		if d := extractCmdTimeout(cmd); d > best {
			best = d
		}
	}
	return best
}

func extractCmdTimeout(cmd string) time.Duration {
	var best time.Duration
	fields := strings.Fields(cmd)
	for i := 0; i < len(fields); i++ {
		tok := strings.Trim(fields[i], `"'`+";&|()")
		switch {
		case tok == "-timeout" || tok == "--timeout":
			if i+1 < len(fields) {
				if d, ok := parseDurationToken(fields[i+1]); ok {
					if d > best {
						best = d
					}
					i++
				}
			}
		case strings.HasPrefix(tok, "-timeout="):
			if d, ok := parseDurationToken(strings.TrimPrefix(tok, "-timeout=")); ok && d > best {
				best = d
			}
		case strings.HasPrefix(tok, "--timeout="):
			if d, ok := parseDurationToken(strings.TrimPrefix(tok, "--timeout=")); ok && d > best {
				best = d
			}
		}
	}
	return best
}

func parseDurationToken(raw string) (time.Duration, bool) {
	cleaned := strings.TrimLeft(raw, `"'(`)
	if idx := strings.IndexAny(cleaned, `"'`+";&|)"); idx >= 0 {
		cleaned = cleaned[:idx]
	}
	if cleaned == "" {
		return 0, false
	}
	d, err := time.ParseDuration(cleaned)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

func RunEvaluate(ctx context.Context, c deskclient.Client, hooks EvaluateHooks, opts EvaluateOptions, out io.Writer) error {
	var mistakeArgs []string
	mistakeArgs = append(mistakeArgs, opts.ExtraArgs...)
	if opts.HasRunTrap {
		mistakeArgs = append(mistakeArgs, "--run", "1")
	}
	if err := deskclient.CheckCommonFlagMistakes("evaluate", mistakeArgs); err != nil {
		return err
	}
	if len(opts.ExtraArgs) > 0 {
		return errors.New(evaluateUsage)
	}
	cmds := make([]string, 0, len(opts.Cmds))
	for _, raw := range opts.Cmds {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return errors.New(evaluateUsage)
		}
		cmds = append(cmds, trimmed)
	}
	timeout, err := ResolveEvaluateTimeout(opts.Timeout, opts.TimeoutExplicit, cmds)
	if err != nil {
		return err
	}

	ref := opts.Ref
	if ref == "" {
		ref = "HEAD"
	}
	dir := opts.Dir
	if dir == "" {
		dir = "."
	}
	baseTrim := strings.TrimSpace(opts.Base)
	pkgTrim := strings.TrimSpace(opts.Pkg)
	testTrim := strings.TrimSpace(opts.Test)
	scenarios, err := resolveEvaluateScenarios(opts.Scenario, opts.Scenarios)
	if err != nil {
		return err
	}
	if opts.CompareBase {
		if opts.Runner != "" || pkgTrim != "" || testTrim != "" {
			return errors.New("флаг -compare-base несовместим с регрессионным режимом (-pkg/-test/-runner)")
		}
	} else if opts.Mutate && (opts.Runner != "" || pkgTrim != "" || testTrim != "") {
		return errors.New("флаг -mutate несовместим с регрессионным режимом (-pkg/-test/-runner)")
	} else if opts.Runner != "" || baseTrim != "" || pkgTrim != "" || testTrim != "" {
		return runRegressionEvaluate(ctx, c, hooks, out, strings.TrimSpace(dir), baseTrim, strings.TrimSpace(ref), pkgTrim, testTrim, scenarios, opts.Runner, cmds, timeout)
	}
	if opts.Mutate {
		if opts.MutateMax < 0 {
			return errors.New("параметр -mutate-max должен быть >= 0")
		}
		if opts.MutateMinScore < 0 || opts.MutateMinScore > 1 {
			return errors.New("параметр -mutate-min-score должен быть в диапазоне [0, 1]")
		}
	}

	if len(cmds) == 0 {
		return errors.New("укажите хотя бы одну команду проверки через -cmd")
	}

	report, err := eval.Evaluate(ctx, eval.Request{
		RepoDir:          strings.TrimSpace(dir),
		Ref:              strings.TrimSpace(ref),
		BaseRef:          baseTrim,
		CompareBase:      opts.CompareBase,
		Mutate:           opts.Mutate,
		MutateBaseRef:    strings.TrimSpace(opts.MutateBase),
		MaxMutants:       opts.MutateMax,
		MinMutationScore: opts.MutateMinScore,
		Commands:         cmds,
		Timeout:          timeout,
	})
	if err != nil {
		return err
	}
	if err := eval.ValidateReportEvidence(report); err != nil {
		return err
	}

	payload := EvalCLIReport{Report: report}
	if len(scenarios) > 0 {
		evs, err := BuildEvalScenarioEvidences(scenarios, report)
		if err != nil {
			return err
		}
		payload.Evidence = evs
		if len(evs) == 1 {
			payload.ScenarioEvidence = &evs[0]
		}
	}
	if !report.DirtyAfterEval {
		if report.Passed {
			payload.OutcomeRecorded, payload.OutcomeError = RecordEvalReportOutcomeWithError(c, ctx, strings.TrimSpace(dir), report)
		}
		if hooks.RecordEvalArtifact != nil {
			payload.ArtifactRecorded = hooks.RecordEvalArtifact(ctx, strings.TrimSpace(dir), report)
		}
	}
	if err := json.NewEncoder(out).Encode(payload); err != nil {
		return err
	}
	if !report.Passed {
		return FormatEvaluateFailure(report, opts.MutateMinScore)
	}
	return nil
}

// FormatEvaluateFailure formats a concise operator-facing error message for a failed evaluation report.
func FormatEvaluateFailure(report eval.Report, minMutationScore float64) error {
	if report.DirtyAfterEval {
		return fmt.Errorf("evaluator обнаружил модификацию дерева во время проверки (%d файлов): tree:%s", len(report.DirtyFiles), report.TreeSHA)
	}
	if report.BaselineCompare != nil && report.BaselineCompare.PreexistingBaseFailure {
		return fmt.Errorf("проверки evaluator завершились с ошибкой (preexisting_base_failure=true, base_exit_code=%d, head_exit_code=%d): tree:%s evidence:%s",
			report.BaselineCompare.BaseExitCode, report.BaselineCompare.HeadExitCode, report.TreeSHA, report.EvidenceSHA256)
	}
	if m := report.Mutation; m != nil && m.Enabled {
		if m.Incomplete || strings.TrimSpace(m.FailureReason) != "" {
			reason := strings.TrimSpace(m.FailureReason)
			if reason == "" {
				reason = "мутационное тестирование не завершено полностью"
			}
			return fmt.Errorf(
				"мутационный гейт не пройден (%s; score=%.2f, killed=%d, survived=%d, timed_out=%d, skipped=%d, errored=%d): tree:%s evidence:%s",
				reason, m.MutationScore, m.MutantsKilled, m.MutantsSurvived, m.MutantsTimedOut, m.MutantsSkipped, m.MutantsErrored, report.TreeSHA, report.EvidenceSHA256,
			)
		}
		if minMutationScore > 0 && m.MutationScore < minMutationScore {
			return fmt.Errorf(
				"мутационный гейт не пройден (mutation_score=%.2f < %.2f, score=%.2f, killed=%d, survived=%d, timed_out=%d, skipped=%d, errored=%d): tree:%s evidence:%s",
				m.MutationScore, minMutationScore, m.MutationScore, m.MutantsKilled, m.MutantsSurvived, m.MutantsTimedOut, m.MutantsSkipped, m.MutantsErrored, report.TreeSHA, report.EvidenceSHA256,
			)
		}
	}
	return fmt.Errorf("проверки evaluator завершились с ошибкой: tree:%s evidence:%s", report.TreeSHA, report.EvidenceSHA256)
}

func runRegressionEvaluate(ctx context.Context, c deskclient.Client, hooks EvaluateHooks, out io.Writer, dir, baseRef, headRef, pkg, testName string, scenarios []string, runner string, cmds []string, timeout time.Duration) error {
	var command string
	if runner == "junit" {
		if len(cmds) != 1 {
			return errors.New("для junit укажите ровно одну команду -cmd")
		}
		command = cmds[0]
	} else if len(cmds) > 0 {
		return errors.New("режим регрессионной проверки (-base/-pkg/-test) несовместим с -cmd")
	}
	if baseRef == "" || pkg == "" || testName == "" {
		return errors.New("для регрессионного режима укажите -base, -pkg и -test")
	}

	report, err := eval.EvaluateRegression(ctx, eval.RegressionRequest{
		Runner: runner, Command: command,
		RepoDir: dir,
		BaseRef: baseRef,
		HeadRef: headRef,
		Package: pkg,
		Test:    testName,
		Timeout: timeout,
	})
	if err != nil {
		return err
	}
	if err := eval.ValidateRegressionEvidence(report); err != nil {
		return err
	}

	payload := RegressionCLIReport{RegressionReport: report}
	if len(scenarios) > 0 {
		evs, err := BuildRegressionScenarioEvidences(scenarios, report)
		if err != nil {
			return err
		}
		payload.Evidence = evs
		if len(evs) == 1 {
			payload.ScenarioEvidence = &evs[0]
		}
	}
	if !report.HeadRun.DirtyAfterEval && !report.BaseRun.DirtyAfterEval {
		if report.Passed && report.Verdict == eval.VerdictConfirmed {
			payload.OutcomeRecorded, payload.OutcomeError = RecordRegressionReportOutcomeWithError(c, ctx, dir, report)
		}
		if hooks.RecordRegressionArtifact != nil {
			payload.ArtifactRecorded = hooks.RecordRegressionArtifact(ctx, dir, report)
		}
	}

	if err := json.NewEncoder(out).Encode(payload); err != nil {
		return err
	}
	if !report.Passed {
		if report.Verdict == eval.VerdictDirtyAfterEval {
			return fmt.Errorf("регрессионная проверка обнаружила модификацию дерева: verdict=%s base_tree:%s head_tree:%s", report.Verdict, report.Base.TreeSHA, report.Head.TreeSHA)
		}
		return fmt.Errorf("регрессионная проверка не подтвердила исправление (%s): %s [evidence:%s]", report.Verdict, report.FailureReason, report.EvidenceSHA256)
	}
	return nil
}

func validateScenarioName(scenario string) error {
	trimmed := strings.TrimSpace(scenario)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") || utf8.RuneCountInString(trimmed) > 200 {
		return errors.New("параметр -scenario должен быть непустой строкой до 200 символов без управляющих символов")
	}
	return nil
}

func resolveEvaluateScenarios(single string, many []string) ([]string, error) {
	total := len(many)
	if strings.TrimSpace(single) != "" {
		total++
	}
	if total == 0 {
		return nil, nil
	}
	raw := make([]string, 0, total)
	if strings.TrimSpace(single) != "" {
		raw = append(raw, single)
	}
	raw = append(raw, many...)

	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		if err := validateScenarioName(item); err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(item)
		if _, dup := seen[trimmed]; dup {
			return nil, fmt.Errorf("повтор сценария %q", trimmed)
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

func BuildEvalScenarioEvidences(scenarios []string, report eval.Report) ([]openspec.ScenarioEvidence, error) {
	out := make([]openspec.ScenarioEvidence, 0, len(scenarios))
	for _, sc := range scenarios {
		ev, err := BuildEvalScenarioEvidence(sc, report)
		if err != nil {
			return nil, err
		}
		out = append(out, *ev)
	}
	return out, nil
}

func BuildRegressionScenarioEvidences(scenarios []string, report eval.RegressionReport) ([]openspec.ScenarioEvidence, error) {
	out := make([]openspec.ScenarioEvidence, 0, len(scenarios))
	for _, sc := range scenarios {
		ev, err := BuildRegressionScenarioEvidence(sc, report)
		if err != nil {
			return nil, err
		}
		out = append(out, *ev)
	}
	return out, nil
}

func FormatEvalTestCommands(checks []eval.CheckResult) string {
	parts := make([]string, 0, len(checks))
	for _, c := range checks {
		cmd := strings.Join(strings.Fields(c.Command), " ")
		if cmd != "" {
			parts = append(parts, cmd)
		}
	}
	return strings.Join(parts, "; ")
}

func BuildEvalScenarioEvidence(scenario string, report eval.Report) (*openspec.ScenarioEvidence, error) {
	if err := validateScenarioName(scenario); err != nil {
		return nil, err
	}
	if err := eval.ValidateReportEvidence(report); err != nil {
		return nil, err
	}
	status := openspec.EvidenceFailed
	if report.Passed && !report.DirtyAfterEval {
		status = openspec.EvidencePassed
	}
	ev := &openspec.ScenarioEvidence{
		Scenario: strings.TrimSpace(scenario),
		Required: true,
		Status:   status,
		Test:     report.Facts.CommandSummary(),
		SHA:      report.CommitSHA,
		TreeSHA:  report.TreeSHA,
		Report:   eval.FormatEvalScenarioReport(report),
	}
	if err := ValidateCodeScenarioEvidence(*ev, report.CommitSHA, report.TreeSHA); err != nil {
		return nil, err
	}
	return ev, nil
}

func BuildRegressionScenarioEvidence(scenario string, report eval.RegressionReport) (*openspec.ScenarioEvidence, error) {
	if err := validateScenarioName(scenario); err != nil {
		return nil, err
	}
	if err := eval.ValidateRegressionEvidence(report); err != nil {
		return nil, err
	}
	status := openspec.EvidenceFailed
	if report.Passed && report.Verdict == eval.VerdictConfirmed && !report.HeadRun.DirtyAfterEval && !report.BaseRun.DirtyAfterEval {
		status = openspec.EvidencePassed
	}
	ev := &openspec.ScenarioEvidence{
		Scenario: strings.TrimSpace(scenario),
		Required: true,
		Status:   status,
		Test:     report.TestID,
		SHA:      report.Head.CommitSHA,
		TreeSHA:  report.Head.TreeSHA,
		Report:   report.ScenarioReport,
	}
	if err := ValidateCodeScenarioEvidence(*ev, report.Head.CommitSHA, report.Head.TreeSHA); err != nil {
		return nil, err
	}
	return ev, nil
}

// validateCodeScenarioEvidence enforces fail-closed verification for code-part scenario evidence:
// status=passed requires explicit non-empty commit SHA, tree_sha, executed test, and an isolated
// evaluation report carrying a valid evidence_sha256 digest bound to that exact commit and tree.
func ValidateCodeScenarioEvidence(ev openspec.ScenarioEvidence, expectedCommitSHA, expectedTreeSHA string) error {
	expectedCommitSHA = strings.TrimSpace(expectedCommitSHA)
	expectedTreeSHA = strings.TrimSpace(expectedTreeSHA)
	if !deskclient.FullSHAPattern.MatchString(expectedCommitSHA) {
		return fmt.Errorf("для кодовой части требуется полный commit_sha, получено %q", expectedCommitSHA)
	}
	if !deskclient.FullSHAPattern.MatchString(expectedTreeSHA) {
		return fmt.Errorf("для кодовой части требуется полный tree_sha, получено %q", expectedTreeSHA)
	}
	if err := validateScenarioName(ev.Scenario); err != nil {
		return err
	}
	status := strings.TrimSpace(ev.Status)
	if !openspec.ValidEvidenceStatus(status) {
		return fmt.Errorf("сценарий %q: недопустимый статус доказательства %q", ev.Scenario, ev.Status)
	}
	sha := strings.TrimSpace(ev.SHA)
	treeSHA := strings.TrimSpace(ev.TreeSHA)
	switch status {
	case openspec.EvidencePassed:
		if strings.TrimSpace(ev.Test) == "" {
			return fmt.Errorf("сценарий %q: для статуса passed укажите фактически выполненный тест", ev.Scenario)
		}
		if sha == "" {
			return fmt.Errorf("сценарий %q: для кодовой части со статусом passed требуется непустой SHA коммита", ev.Scenario)
		}
		if sha != expectedCommitSHA {
			return fmt.Errorf("сценарий %q: SHA кода %q не совпадает с коммитом %q", ev.Scenario, sha, expectedCommitSHA)
		}
		if treeSHA == "" {
			return fmt.Errorf("сценарий %q: для кодовой части со статусом passed требуется непустой tree_sha", ev.Scenario)
		}
		if treeSHA != expectedTreeSHA {
			return fmt.Errorf("сценарий %q: tree_sha %q не совпадает с деревом коммита %q", ev.Scenario, treeSHA, expectedTreeSHA)
		}
		if _, err := eval.ValidateIsolatedScenarioReport(ev.Report, expectedCommitSHA, expectedTreeSHA); err != nil {
			return fmt.Errorf("сценарий %q: %w", ev.Scenario, err)
		}
	case openspec.EvidenceFailed, openspec.EvidenceSkipped:
		if sha != "" && sha != expectedCommitSHA {
			return fmt.Errorf("сценарий %q: SHA кода %q не совпадает с коммитом %q", ev.Scenario, sha, expectedCommitSHA)
		}
		if treeSHA != "" && treeSHA != expectedTreeSHA {
			return fmt.Errorf("сценарий %q: tree_sha %q не совпадает с деревом коммита %q", ev.Scenario, treeSHA, expectedTreeSHA)
		}
	}
	return nil
}
