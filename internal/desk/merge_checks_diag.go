package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/desk/dbgen"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
)

const (
	l4CodeMissingCmd  = "l4_missing_cmd"
	l4CodeCheckFailed = "l4_check_failed"
	l4CodeDirtyEval   = "l4_dirty_eval"
	l4CodeInterrupted = "l4_interrupted"
	l4CodeEvalFailed  = "l4_eval_failed"

	l4ArtifactGroupKey       = "l4-merge-check"
	l4ArtifactMaxBytes       = 128 << 10 // 128 KiB
	l4MaxDirtyFilesInSummary = 20
	l4MaxFirstFailureRunes   = 240
	l4ArtifactPersistTimeout = 5 * time.Second
)

type mergeCheckDiagnostic struct {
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

type mergeCheckError struct {
	Diagnostic mergeCheckDiagnostic
}

func (e *mergeCheckError) Error() string {
	if e == nil {
		return ""
	}
	return formatMergeCheckDiagnostic(e.Diagnostic)
}

func (e *mergeCheckError) Unwrap() error {
	if e == nil {
		return nil
	}
	return problem(e.Error())
}

func mergeProblem(err error) error {
	if err == nil {
		return nil
	}
	var mce *mergeCheckError
	if errors.As(err, &mce) {
		return err
	}
	var p problem
	if errors.As(err, &p) {
		return err
	}
	return problem(err.Error())
}

func newMissingMergeCheckError(scenario string) error {
	return &mergeCheckError{
		Diagnostic: mergeCheckDiagnostic{
			Code:     l4CodeMissingCmd,
			Scenario: strings.TrimSpace(scenario),
		},
	}
}

func (s mergeSuite) scenarioAt(index int) string {
	if index >= 0 && index < len(s.scenarios) {
		if name := strings.TrimSpace(s.scenarios[index]); name != "" {
			return name
		}
	}
	if index >= 0 && index < len(s.commands) {
		if cmd := strings.TrimSpace(s.commands[index]); cmd != "" {
			return cmd
		}
	}
	return fmt.Sprintf("check#%d", index+1)
}

func (s mergeSuite) dirtyScenarioLabel() string {
	if len(s.commands) == 0 {
		return "l4"
	}
	var names []string
	for i := range s.commands {
		name := s.scenarioAt(i)
		if name == "git diff --check" && len(s.commands) > 1 {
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

func diagnoseMergeEvalReport(s mergeSuite, commit, tree string, report eval.Report, evalErr, ctxErr error) error {
	resolvedTree := firstNonEmptyTrimmed(report.TreeSHA, tree)
	resolvedCommit := firstNonEmptyTrimmed(report.CommitSHA, commit)
	if ctxErr != nil {
		return &mergeCheckError{Diagnostic: mergeCheckDiagnostic{Code: l4CodeInterrupted, TreeSHA: resolvedTree, CommitSHA: resolvedCommit}}
	}
	if evalErr != nil || report.CommitSHA != commit || report.TreeSHA != tree || len(report.Checks) != len(s.commands) {
		first := ""
		if evalErr != nil {
			first = extractFirstFailureLine(evalErr.Error())
		}
		return &mergeCheckError{Diagnostic: mergeCheckDiagnostic{
			Code: l4CodeEvalFailed, TreeSHA: resolvedTree, CommitSHA: resolvedCommit, FirstFailure: first,
		}}
	}
	if report.DirtyAfterEval {
		out := combinedEvalOutput(report.Checks)
		return &mergeCheckError{Diagnostic: mergeCheckDiagnostic{
			Code: l4CodeDirtyEval, Scenario: s.dirtyScenarioLabel(), TreeSHA: resolvedTree, CommitSHA: resolvedCommit,
			DirtyFiles: normalizeDirtyFiles(report.DirtyFiles), FirstFailure: extractFirstFailureLine(out), Output: out,
		}}
	}
	for i, check := range report.Checks {
		if check.ExitCode < 0 {
			return &mergeCheckError{Diagnostic: mergeCheckDiagnostic{
				Code: l4CodeInterrupted, Scenario: s.scenarioAt(i), Command: s.commands[i], Index: i + 1, Total: len(s.commands),
				TreeSHA: resolvedTree, CommitSHA: resolvedCommit, FirstFailure: extractFirstFailureLine(check.Output), Output: check.Output,
			}}
		}
		if check.Command != s.commands[i] || !check.Passed {
			return &mergeCheckError{Diagnostic: mergeCheckDiagnostic{
				Code: l4CodeCheckFailed, Scenario: s.scenarioAt(i), Command: s.commands[i], Index: i + 1, Total: len(s.commands),
				ExitCode: check.ExitCode, TreeSHA: resolvedTree, CommitSHA: resolvedCommit,
				FirstFailure: extractFirstFailureLine(check.Output), Output: check.Output,
			}}
		}
	}
	if !report.Passed {
		return &mergeCheckError{Diagnostic: mergeCheckDiagnostic{Code: l4CodeEvalFailed, TreeSHA: resolvedTree, CommitSHA: resolvedCommit}}
	}
	return nil
}

func formatMergeCheckDiagnostic(d mergeCheckDiagnostic) string {
	scenario := firstNonEmptyTrimmed(d.Scenario, d.Command, "l4")
	var msg string
	switch d.Code {
	case l4CodeMissingCmd:
		if scenario == "*" {
			msg = fmt.Sprintf(
				"Для кода нужна проверка проекта. Укажите её в локальных настройках проекта или VRN_MERGE_CHECKS [%s: scenario=%s].",
				l4CodeMissingCmd, scenario,
			)
		} else {
			msg = fmt.Sprintf(
				"Для проверки «%s» нужна команда в файле проекта или VRN_MERGE_CHECKS [%s: scenario=%s].",
				scenario, l4CodeMissingCmd, scenario,
			)
		}
	case l4CodeDirtyEval:
		dirtySummary := formatDirtyFilesSummary(d.DirtyFiles)
		msg = fmt.Sprintf(
			"Проверка («%s») изменила файлы [%s: scenario=%s, tree_sha=%s, dirty_files=%s]. Исправьте проверку и повторите слияние.",
			scenario, l4CodeDirtyEval, scenario, d.TreeSHA, dirtySummary,
		)
	case l4CodeCheckFailed:
		prefix := fmt.Sprintf("Проверка L4 («%s»)", scenario)
		if d.Index > 0 && d.Total > 0 {
			prefix = fmt.Sprintf("Проверка %d из %d («%s»)", d.Index, d.Total, scenario)
		}
		msg = fmt.Sprintf(
			"%s не прошла (код %d) [%s: scenario=%s, exit_code=%d, tree_sha=%s]. Ветка не изменена. Исправьте причину и повторите слияние.",
			prefix, d.ExitCode, l4CodeCheckFailed, scenario, d.ExitCode, d.TreeSHA,
		)
	case l4CodeInterrupted:
		if d.Index > 0 && d.Total > 0 {
			msg = fmt.Sprintf(
				"Проверка %d из %d («%s») прервана [%s: scenario=%s, tree_sha=%s]. Сверьте состояние Git.",
				d.Index, d.Total, scenario, l4CodeInterrupted, scenario, d.TreeSHA,
			)
		} else {
			msg = fmt.Sprintf("Проверка слияния прервана [%s: tree_sha=%s]. Сверьте состояние Git.", l4CodeInterrupted, d.TreeSHA)
		}
	default:
		msg = fmt.Sprintf("Не удалось проверить итоговое дерево [%s: tree_sha=%s]. Повторите слияние.", l4CodeEvalFailed, d.TreeSHA)
	}
	if d.FirstFailure != "" && d.Code != l4CodeMissingCmd {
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

func extractFirstFailureLine(output string) string {
	var firstMeaningful, firstAny string
	for _, raw := range strings.Split(output, "\n") {
		line := sanitizeSingleLine(raw, l4MaxFirstFailureRunes)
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

func sanitizeSingleLine(raw string, maxRunes int) string {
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
	if len(files) <= l4MaxDirtyFilesInSummary {
		return strings.Join(files, ", ")
	}
	head := strings.Join(files[:l4MaxDirtyFilesInSummary], ", ")
	return fmt.Sprintf("%s (+%d)", head, len(files)-l4MaxDirtyFilesInSummary)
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

func shouldPersistL4Artifact(d mergeCheckDiagnostic) bool {
	switch d.Code {
	case l4CodeCheckFailed:
		return true
	case l4CodeDirtyEval:
		return len(d.DirtyFiles) > 0 || strings.TrimSpace(d.Output) != ""
	case l4CodeInterrupted:
		return strings.TrimSpace(d.Output) != ""
	default:
		return false
	}
}

func buildL4ArtifactPayload(d mergeCheckDiagnostic) string {
	var b strings.Builder
	fmt.Fprintf(&b, "code: %s\n", d.Code)
	if d.Scenario != "" {
		fmt.Fprintf(&b, "scenario: %s\n", sanitizeSingleLine(d.Scenario, 200))
	}
	if d.Command != "" {
		fmt.Fprintf(&b, "command: %s\n", sanitizeSingleLine(d.Command, 500))
	}
	if d.Index > 0 && d.Total > 0 {
		fmt.Fprintf(&b, "check: %d/%d\n", d.Index, d.Total)
	}
	if d.Code == l4CodeCheckFailed {
		fmt.Fprintf(&b, "exit_code: %d\n", d.ExitCode)
	}
	if d.CommitSHA != "" {
		fmt.Fprintf(&b, "commit_sha: %s\n", d.CommitSHA)
	}
	if d.TreeSHA != "" {
		fmt.Fprintf(&b, "tree_sha: %s\n", d.TreeSHA)
	}
	if d.FirstFailure != "" {
		fmt.Fprintf(&b, "first_failure: %s\n", sanitizeSingleLine(d.FirstFailure, l4MaxFirstFailureRunes))
	}
	if len(d.DirtyFiles) > 0 {
		fmt.Fprintf(&b, "dirty_files: %s\n", strings.Join(d.DirtyFiles, ", "))
	}
	b.WriteString("--- output ---\n")
	if strings.TrimSpace(d.Output) == "" {
		b.WriteString("(empty command output)\n")
	} else {
		b.WriteString(d.Output)
		if !strings.HasSuffix(d.Output, "\n") {
			b.WriteByte('\n')
		}
	}
	return truncateUTF8Bytes(b.String(), l4ArtifactMaxBytes)
}

func buildL4ArtifactCaption(d mergeCheckDiagnostic) string {
	scenario := firstNonEmptyTrimmed(d.Scenario, d.Command, "l4")
	var raw string
	switch d.Code {
	case l4CodeDirtyEval:
		raw = fmt.Sprintf("L4 %s: scenario=%s tree_sha=%s dirty_files=%s", d.Code, scenario, d.TreeSHA, formatDirtyFilesSummary(d.DirtyFiles))
	case l4CodeCheckFailed:
		raw = fmt.Sprintf("L4 %s: scenario=%s exit_code=%d tree_sha=%s", d.Code, scenario, d.ExitCode, d.TreeSHA)
		if d.FirstFailure != "" {
			raw += " first_failure=" + d.FirstFailure
		}
	default:
		raw = fmt.Sprintf("L4 %s: scenario=%s tree_sha=%s", d.Code, scenario, d.TreeSHA)
	}
	return sanitizeSingleLine(raw, reviewArtifactMaxCaptionRunes)
}

func truncateUTF8Bytes(raw string, maxBytes int) string {
	clean := strings.ToValidUTF8(strings.ReplaceAll(raw, "\x00", ""), "\uFFFD")
	if maxBytes <= 0 || len(clean) <= maxBytes {
		return clean
	}
	const suffix = "\n... [truncated]"
	if maxBytes <= len(suffix) {
		return suffix[:maxBytes]
	}
	limit := maxBytes - len(suffix)
	for limit > 0 && !utf8.RuneStart(clean[limit]) {
		limit--
	}
	return clean[:limit] + suffix
}

func resolveMergeArtifactScope(data json.RawMessage, repoKey string, p gitcheck.Integration) (reqID int64, taskKey, partKey string) {
	if len(data) == 0 {
		return 0, "", ""
	}
	var snap struct {
		Tasks []struct {
			Number int `json:"number"`
			Parts  []struct {
				Key     string            `json:"key"`
				Request int64             `json:"request"`
				Commits map[string]string `json:"commits"`
			} `json:"parts"`
		} `json:"tasks"`
	}
	if json.Unmarshal(data, &snap) != nil {
		return 0, "", ""
	}
	commitSet := make(map[string]struct{}, len(p.Commits)+1)
	for _, c := range p.Commits {
		if c != "" {
			commitSet[c] = struct{}{}
		}
	}
	if p.SHA != "" {
		commitSet[p.SHA] = struct{}{}
	}
	for _, task := range snap.Tasks {
		for _, part := range task.Parts {
			sha := part.Commits[repoKey]
			if sha == "" || part.Request <= 0 {
				continue
			}
			if _, ok := commitSet[sha]; !ok {
				continue
			}
			tKey := ""
			if task.Number > 0 {
				tKey = fmt.Sprintf("VRN-%d", task.Number)
			}
			if sha == p.SHA {
				return part.Request, tKey, part.Key
			}
			if reqID == 0 {
				reqID, taskKey, partKey = part.Request, tKey, part.Key
			}
		}
	}
	return reqID, taskKey, partKey
}

func (a *App) attachMergeFailureArtifact(
	ctx context.Context,
	repo gitcheck.Repository,
	p gitcheck.Integration,
	data json.RawMessage,
	err error,
) error {
	if err == nil || a == nil || a.db == nil {
		return err
	}
	var mce *mergeCheckError
	if !errors.As(err, &mce) || mce.Diagnostic.ArtifactID > 0 || !shouldPersistL4Artifact(mce.Diagnostic) {
		return err
	}
	treeSHA := strings.ToLower(strings.TrimSpace(mce.Diagnostic.TreeSHA))
	if !isValidHexSHA40(treeSHA) {
		return err
	}
	reqID, taskKey, partKey := resolveMergeArtifactScope(data, repo.Key, p)
	if reqID == 0 && len(p.Commits) > 0 {
		qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l4ArtifactPersistTimeout)
		rows, qErr := dbgen.New(a.db).MergeListPendingRequestsByCommits(qCtx, dbgen.MergeListPendingRequestsByCommitsParams{
			Repo:    repo.Key,
			Branch:  repo.Branch,
			Commits: p.Commits,
		})
		cancel()
		if qErr == nil && len(rows) > 0 {
			reqID = rows[0].RequestID
		}
	}
	if reqID == 0 && (taskKey == "" || partKey == "") {
		return err
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l4ArtifactPersistTimeout)
	defer cancel()

	rawLog := buildL4ArtifactPayload(mce.Diagnostic)
	scrubbed, scrubErr := scrubArtifactText(persistCtx, rawLog, false)
	if scrubErr != nil {
		log.Printf("Не удалось очистить лог L4 перед сохранением артефакта: %v", scrubErr)
		return err
	}
	scrubbed = truncateUTF8Bytes(scrubbed, l4ArtifactMaxBytes)
	caption := buildL4ArtifactCaption(mce.Diagnostic)
	if scrubbedCaption, capErr := scrubArtifactText(persistCtx, caption, false); capErr == nil {
		caption = sanitizeSingleLine(scrubbedCaption, reviewArtifactMaxCaptionRunes)
	}
	dto, status, errMsg := a.persistReviewArtifact(persistCtx, validatedArtifactInput{
		requestID:  reqID,
		taskKey:    taskKey,
		partKey:    partKey,
		treeSHA:    treeSHA,
		kind:       "command_log",
		provenance: "harness_captured",
		caption:    caption,
		groupKey:   l4ArtifactGroupKey,
		mediaType:  "text/plain",
	}, []byte(scrubbed))
	if status != http.StatusOK || dto.ID <= 0 {
		log.Printf("Не удалось сохранить review_artifact для сбоя L4 (%d): %s", status, errMsg)
		return err
	}
	cloned := *mce
	cloned.Diagnostic.ArtifactID = dto.ID
	cloned.Diagnostic.ArtifactURL = dto.ContentURL
	return &cloned
}
