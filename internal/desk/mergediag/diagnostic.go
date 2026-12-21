// Package mergediag classifies merge check results and formats diagnostics
// without executing checks or accessing Desk storage.
package mergediag

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/eval"
)

const (
	MissingCmd     = "l4_missing_cmd"
	CheckFailed    = "l4_check_failed"
	DirtyEval      = "l4_dirty_eval"
	Interrupted    = "l4_interrupted"
	MutationFailed = "l4_mutation_failed"
	EvalFailed     = "l4_eval_failed"

	maxDirtyFilesInSummary = 20
	maxFirstFailureRunes   = 240
)

// Diagnostic describes a failed merge check. Output is reserved for the
// artifact log and is excluded from JSON.
type Diagnostic struct {
	Code         string   `json:"code"`
	Scenario     string   `json:"scenario,omitempty"`
	Command      string   `json:"command,omitempty"`
	Index        int      `json:"index,omitempty"`
	Total        int      `json:"total,omitempty"`
	ExitCode     int      `json:"exit_code,omitempty"`
	TreeSHA      string   `json:"tree_sha,omitempty"`
	CommitSHA    string   `json:"commit_sha,omitempty"`
	FirstFailure string   `json:"first_failure,omitempty"`
	DirtyFiles   []string `json:"dirty_files,omitempty"`
	Output       string   `json:"-"`
	ArtifactID   int64    `json:"artifact_id,omitempty"`
	ArtifactURL  string   `json:"artifact_url,omitempty"`
}

// Suite holds the expected commands and their optional display names.
type Suite struct {
	Commands  []string
	Scenarios []string
}

func (s Suite) scenarioAt(index int) string {
	if index >= 0 && index < len(s.Scenarios) {
		if name := strings.TrimSpace(s.Scenarios[index]); name != "" {
			return name
		}
	}
	if index >= 0 && index < len(s.Commands) {
		if cmd := strings.TrimSpace(s.Commands[index]); cmd != "" {
			return cmd
		}
	}
	return fmt.Sprintf("check#%d", index+1)
}

func (s Suite) dirtyScenarioLabel() string {
	if len(s.Commands) == 0 {
		return "l4"
	}
	var names []string
	for i := range s.Commands {
		name := s.scenarioAt(i)
		if name == "git diff --check" && len(s.Commands) > 1 {
			continue
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return s.scenarioAt(0)
	}
	return strings.Join(names, ", ")
}

// Diagnose returns nil only for a successful report matching the exact
// commit, tree and ordered commands. Cancellation takes precedence.
func (s Suite) Diagnose(commit, tree string, report eval.Report, evalErr, ctxErr error) *Diagnostic {
	d := &Diagnostic{
		TreeSHA:   cmp.Or(strings.TrimSpace(report.TreeSHA), strings.TrimSpace(tree)),
		CommitSHA: cmp.Or(strings.TrimSpace(report.CommitSHA), strings.TrimSpace(commit)),
	}
	switch {
	case ctxErr != nil:
		d.Code = Interrupted
	case evalErr != nil || report.CommitSHA != commit || report.TreeSHA != tree || len(report.Checks) != len(s.Commands):
		d.Code = EvalFailed
		if evalErr != nil {
			d.FirstFailure = FirstFailureLine(evalErr.Error())
		}
	case report.DirtyAfterEval:
		d.Code = DirtyEval
		d.Scenario = s.dirtyScenarioLabel()
		d.DirtyFiles = normalizeDirtyFiles(report.DirtyFiles)
		d.Output = combinedEvalOutput(report.Checks)
		d.FirstFailure = FirstFailureLine(d.Output)
	default:
		for i, check := range report.Checks {
			if check.ExitCode < 0 {
				d.Code = Interrupted
			} else if check.Command != s.Commands[i] || !check.Passed {
				d.Code = CheckFailed
				d.ExitCode = check.ExitCode
			} else {
				continue
			}
			d.Scenario, d.Command = s.scenarioAt(i), s.Commands[i]
			d.Index, d.Total = i+1, len(s.Commands)
			d.FirstFailure, d.Output = FirstFailureLine(check.Output), check.Output
			return d
		}
		if report.Passed {
			return nil
		}
		if isMutationGateFailure(report.Mutation) {
			d.Code = MutationFailed
			d.Scenario = "mutation"
			d.FirstFailure = formatMutationFirstFailure(report.Mutation)
			d.Output = formatMutationOutput(report.Mutation)
			return d
		}
		d.Code = EvalFailed
	}
	return d
}

// Format renders the operator-facing summary without appending the full log.
func (d Diagnostic) Format() string {
	scenario := cmp.Or(strings.TrimSpace(d.Scenario), strings.TrimSpace(d.Command), "l4")
	var msg string
	switch d.Code {
	case MissingCmd:
		if scenario == "*" {
			msg = fmt.Sprintf(
				"Для кода нужна проверка проекта. Укажите её в локальных настройках проекта или VRN_MERGE_CHECKS [%s: scenario=%s].",
				MissingCmd, scenario,
			)
		} else {
			msg = fmt.Sprintf(
				"Для проверки «%s» нужна команда в файле проекта или VRN_MERGE_CHECKS [%s: scenario=%s].",
				scenario, MissingCmd, scenario,
			)
		}
	case DirtyEval:
		dirtySummary := formatDirtyFilesSummary(d.DirtyFiles)
		msg = fmt.Sprintf(
			"Проверка («%s») изменила файлы [%s: scenario=%s, tree_sha=%s, dirty_files=%s]. Исправьте проверку и повторите слияние.",
			scenario, DirtyEval, scenario, d.TreeSHA, dirtySummary,
		)
	case CheckFailed:
		prefix := fmt.Sprintf("Проверка A4 («%s»)", scenario)
		if d.Index > 0 && d.Total > 0 {
			prefix = fmt.Sprintf("Проверка %d из %d («%s»)", d.Index, d.Total, scenario)
		}
		msg = fmt.Sprintf(
			"%s не прошла (код %d) [%s: scenario=%s, exit_code=%d, tree_sha=%s]. Ветка не изменена. Исправьте причину и повторите слияние.",
			prefix, d.ExitCode, CheckFailed, scenario, d.ExitCode, d.TreeSHA,
		)
	case Interrupted:
		if d.Index > 0 && d.Total > 0 {
			msg = fmt.Sprintf(
				"Проверка %d из %d («%s») прервана [%s: scenario=%s, tree_sha=%s]. Сверьте состояние Git.",
				d.Index, d.Total, scenario, Interrupted, scenario, d.TreeSHA,
			)
		} else {
			msg = fmt.Sprintf("Проверка слияния прервана [%s: tree_sha=%s]. Сверьте состояние Git.", Interrupted, d.TreeSHA)
		}
	case MutationFailed:
		msg = fmt.Sprintf(
			"Мутационный гейт A4 («%s») не пройден [%s: scenario=%s, tree_sha=%s]. Ветка не изменена. Усильте тесты или устраните причину сбоя и повторите слияние.",
			scenario, MutationFailed, scenario, d.TreeSHA,
		)
	default:
		msg = fmt.Sprintf("Не удалось проверить итоговое дерево [%s: tree_sha=%s]. Повторите слияние.", EvalFailed, d.TreeSHA)
	}
	if d.FirstFailure != "" && d.Code != MissingCmd {
		msg += fmt.Sprintf(" Причина: %s.", strings.TrimRight(d.FirstFailure, "."))
	}
	if d.ArtifactID > 0 {
		url := d.ArtifactURL
		if url == "" {
			url = fmt.Sprintf("/api/review-artifacts/%d/content", d.ArtifactID)
		}
		msg += fmt.Sprintf(" Лог: artifact_id=%d (%s).", d.ArtifactID, url)
	}
	return msg
}

// FirstFailureLine selects a concise failure reason from command output.
func FirstFailureLine(output string) string {
	var firstMeaningful, firstAny string
	for raw := range strings.SplitSeq(output, "\n") {
		line := SingleLine(raw, maxFirstFailureRunes)
		if line == "" {
			continue
		}
		if firstAny == "" {
			firstAny = line
		}
		if isIgnorableOutputLine(line) {
			continue
		}
		if isHighSignalFailureLine(line) {
			return line
		}
		if firstMeaningful == "" {
			firstMeaningful = line
		}
	}
	if firstMeaningful != "" {
		return firstMeaningful
	}
	return firstAny
}

func isIgnorableOutputLine(line string) bool {
	return strings.HasPrefix(line, "=== RUN ") ||
		strings.HasPrefix(line, "=== PAUSE ") ||
		strings.HasPrefix(line, "=== CONT ") ||
		strings.HasPrefix(line, "--- PASS:") ||
		line == "PASS" ||
		strings.HasPrefix(line, "ok ") ||
		strings.HasPrefix(line, "? ")
}

func isHighSignalFailureLine(line string) bool {
	lower := strings.ToLower(line)
	for _, marker := range []string{
		"--- fail:",
		"fail:",
		"panic:",
		"fatal:",
		"error:",
		"trailing whitespace",
		"leftover conflict marker",
		"assertion failed",
		"cannot find",
		"undefined:",
		"syntax error",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return strings.HasPrefix(line, "FAIL ") || strings.HasPrefix(line, "FAIL\t")
}

// SingleLine removes control characters and bounds the result in runes.
func SingleLine(raw string, maxRunes int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\t' || r == '\r' || r == '\n' {
			return ' '
		}
		if r == 0 || (unicode.IsControl(r) && r != ' ') {
			return -1
		}
		return r
	}, strings.ToValidUTF8(raw, ""))
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func normalizeDirtyFiles(files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		trimmed := strings.TrimSpace(f)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func formatDirtyFilesSummary(files []string) string {
	if len(files) == 0 {
		return "<unknown>"
	}
	if len(files) <= maxDirtyFilesInSummary {
		return strings.Join(files, ", ")
	}
	head := strings.Join(files[:maxDirtyFilesInSummary], ", ")
	return fmt.Sprintf("%s (+%d)", head, len(files)-maxDirtyFilesInSummary)
}

func combinedEvalOutput(checks []eval.CheckResult) string {
	var parts []string
	for _, c := range checks {
		out := strings.TrimSpace(c.Output)
		if out == "" {
			continue
		}
		if len(checks) == 1 {
			parts = append(parts, out)
		} else {
			parts = append(parts, fmt.Sprintf("$ %s\n%s", c.Command, out))
		}
	}
	return strings.Join(parts, "\n\n")
}

func isMutationGateFailure(m *eval.MutationSummary) bool {
	if m == nil || !m.Enabled {
		return false
	}
	return m.Incomplete ||
		strings.TrimSpace(m.FailureReason) != "" ||
		m.MutantsSurvived > 0 ||
		m.MutantsTimedOut > 0 ||
		m.MutantsSkipped > 0
}

func formatMutationFirstFailure(m *eval.MutationSummary) string {
	stats := fmt.Sprintf("score=%.2f, killed=%d, survived=%d, timed_out=%d, skipped=%d",
		m.MutationScore, m.MutantsKilled, m.MutantsSurvived, m.MutantsTimedOut, m.MutantsSkipped)
	if m.MutantsErrored > 0 {
		stats += fmt.Sprintf(", errored=%d", m.MutantsErrored)
	}
	reason := strings.TrimSpace(m.FailureReason)
	if reason == "" {
		reason = "мутационный гейт не пройден"
	}
	return SingleLine(fmt.Sprintf("%s (%s)", reason, stats), maxFirstFailureRunes)
}

func formatMutationOutput(m *eval.MutationSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "mutation_score: %.2f\n", m.MutationScore)
	if m.BaseRef != "" {
		fmt.Fprintf(&b, "base_ref: %s\n", m.BaseRef)
	}
	fmt.Fprintf(&b, "mutants: generated=%d total=%d killed=%d survived=%d timed_out=%d errored=%d skipped=%d incomplete=%t\n",
		m.MutantsGenerated, m.MutantsTotal, m.MutantsKilled, m.MutantsSurvived, m.MutantsTimedOut, m.MutantsErrored, m.MutantsSkipped, m.Incomplete)
	if reason := strings.TrimSpace(m.FailureReason); reason != "" {
		fmt.Fprintf(&b, "failure_reason: %s\n", reason)
	}
	if len(m.Findings) > 0 {
		b.WriteString("findings:\n")
		for _, f := range m.Findings {
			fmt.Fprintf(&b, "- [%s] %s:%d (%s): %q -> %q\n", f.Status, f.File, f.Line, f.Kind, f.Original, f.Mutated)
		}
	}
	return b.String()
}
