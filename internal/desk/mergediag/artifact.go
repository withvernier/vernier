package mergediag

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/eval"
)

// MaxLogBytes applies both before and after the caller scrubs the artifact.
const (
	MaxLogBytes              = 128 << 10
	maxDirtyFilesHeaderBytes = 64 << 10
)

func budgetSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Second - 1) / time.Second)
}

func (s Suite) attachTimeoutCheck(d *Diagnostic, checks []eval.CheckResult) {
	for i, check := range checks {
		if check.FailureKind != eval.FailureTimeout {
			continue
		}
		d.Scenario, d.Command = s.scenarioAt(i), check.Command
		if i < len(s.Commands) {
			d.Command = s.Commands[i]
		}
		d.Index, d.Total = i+1, max(len(s.Commands), len(checks))
		d.FirstFailure, d.Output = FirstFailureLine(check.Output), check.Output
		return
	}
}

// HasArtifact reports whether this failure contains evidence worth saving.
func (d Diagnostic) HasArtifact() bool {
	switch d.Code {
	case CheckFailed, MutationFailed, Timeout:
		return true
	case DirtyEval:
		return len(d.DirtyFiles) > 0 || strings.TrimSpace(d.Output) != ""
	case Interrupted:
		return strings.TrimSpace(d.Output) != ""
	default:
		return false
	}
}

// ArtifactLog builds the bounded, unsanitized log. Scrub before storage.
func (d Diagnostic) ArtifactLog() string {
	var b strings.Builder
	fmt.Fprintf(&b, "code: %s\n", d.Code)
	if d.Scenario != "" {
		fmt.Fprintf(&b, "scenario: %s\n", SingleLine(d.Scenario, 200))
	}
	if d.Command != "" {
		fmt.Fprintf(&b, "command: %s\n", singleLinePreserveSpaces(d.Command, 500))
	}
	if d.ActualCommand != "" {
		fmt.Fprintf(&b, "actual_command: %s\n", singleLinePreserveSpaces(d.ActualCommand, 500))
	}
	if d.Index > 0 && d.Total > 0 {
		fmt.Fprintf(&b, "check: %d/%d\n", d.Index, d.Total)
	}
	if d.Code == CheckFailed && !d.isCommandMismatch() {
		fmt.Fprintf(&b, "exit_code: %d\n", d.ExitCode)
	}
	if d.BudgetSec > 0 {
		fmt.Fprintf(&b, "budget_sec: %d\n", d.BudgetSec)
	}
	if d.CommitSHA != "" {
		fmt.Fprintf(&b, "commit_sha: %s\n", d.CommitSHA)
	}
	if d.TreeSHA != "" {
		fmt.Fprintf(&b, "tree_sha: %s\n", d.TreeSHA)
	}
	if d.FirstFailure != "" {
		fmt.Fprintf(&b, "first_failure: %s\n", SingleLine(d.FirstFailure, maxFirstFailureRunes))
	}
	if files := normalizeDirtyFiles(d.DirtyFiles); len(files) > 0 {
		encoded, omitted := formatDirtyFilesHeader(files, maxDirtyFilesHeaderBytes)
		if encoded != "" {
			fmt.Fprintf(&b, "dirty_files: %s\n", encoded)
		}
		if omitted > 0 {
			fmt.Fprintf(&b, "dirty_files_truncated: %d\n", omitted)
		}
	}
	b.WriteString("--- output ---\n")
	if strings.TrimSpace(d.Output) == "" {
		if d.Code == MutationFailed {
			b.WriteString("(empty mutation output)\n")
		} else {
			b.WriteString("(empty command output)\n")
		}
	} else {
		b.WriteString(d.Output)
		if !strings.HasSuffix(d.Output, "\n") {
			b.WriteByte('\n')
		}
	}
	return LimitLog(b.String())
}

// ArtifactCaption builds a single-line caption. Scrub before storage.
func (d Diagnostic) ArtifactCaption(maxRunes int) string {
	scenario := cmp.Or(strings.TrimSpace(d.Scenario), strings.TrimSpace(d.Command), "l4")
	var raw string
	switch d.Code {
	case DirtyEval:
		raw = fmt.Sprintf("A4 %s: scenario=%s tree_sha=%s dirty_files=%s", d.Code, scenario, d.TreeSHA, formatDirtyFilesSummary(d.DirtyFiles))
	case CheckFailed:
		if d.isCommandMismatch() {
			raw = fmt.Sprintf("A4 %s: scenario=%s expected_command=%s actual_command=%s tree_sha=%s", d.Code, scenario, cmp.Or(d.Command, scenario), d.ActualCommand, d.TreeSHA)
		} else {
			raw = fmt.Sprintf("A4 %s: scenario=%s exit_code=%d tree_sha=%s", d.Code, scenario, d.ExitCode, d.TreeSHA)
		}
		if d.FirstFailure != "" {
			raw += " first_failure=" + d.FirstFailure
		}
	case Timeout:
		raw = fmt.Sprintf("A4 %s: scenario=%s tree_sha=%s", d.Code, scenario, d.TreeSHA)
		if d.BudgetSec > 0 {
			raw += fmt.Sprintf(" budget_sec=%d", d.BudgetSec)
		}
		if d.FirstFailure != "" {
			raw += " first_failure=" + d.FirstFailure
		}
	case MutationFailed:
		raw = fmt.Sprintf("A4 %s: scenario=%s tree_sha=%s", d.Code, scenario, d.TreeSHA)
		if d.FirstFailure != "" {
			raw += " first_failure=" + d.FirstFailure
		}
	default:
		raw = fmt.Sprintf("A4 %s: scenario=%s tree_sha=%s", d.Code, scenario, d.TreeSHA)
	}
	return SingleLine(raw, maxRunes)
}

// LimitLog removes NULs and truncates on a UTF-8 character boundary.
func LimitLog(raw string) string {
	clean := strings.ToValidUTF8(strings.ReplaceAll(raw, "\x00", ""), "\uFFFD")
	if len(clean) <= MaxLogBytes {
		return clean
	}
	const suffix = "\n... [truncated]"
	limit := MaxLogBytes - len(suffix)
	for limit > 0 && !utf8.RuneStart(clean[limit]) {
		limit--
	}
	return clean[:limit] + suffix
}

// ParseLog reads only the structured header. Command output is untrusted
// and must never override diagnostic fields.
func ParseLog(raw string) (Diagnostic, bool) {
	var d Diagnostic
	hasSeparator := false
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "--- output ---" {
			hasSeparator = true
			break
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "code":
			d.Code = val
		case "scenario":
			d.Scenario = val
		case "command":
			d.Command = val
		case "actual_command":
			d.ActualCommand = val
		case "check":
			if idxStr, totStr, hasSlash := strings.Cut(val, "/"); hasSlash {
				if idx, err := strconv.Atoi(strings.TrimSpace(idxStr)); err == nil {
					d.Index = idx
				}
				if tot, err := strconv.Atoi(strings.TrimSpace(totStr)); err == nil {
					d.Total = tot
				}
			}
		case "exit_code":
			if code, err := strconv.Atoi(val); err == nil {
				d.ExitCode = code
			}
		case "budget_sec":
			if sec, err := strconv.Atoi(val); err == nil && sec > 0 {
				d.BudgetSec = sec
			}
		case "commit_sha":
			d.CommitSHA = val
		case "tree_sha":
			d.TreeSHA = val
		case "first_failure":
			d.FirstFailure = val
		case "dirty_files":
			if val != "" {
				files, valid := parseDirtyFilesHeader(val)
				if !valid {
					return Diagnostic{}, false
				}
				d.DirtyFiles = files
			}
		case "dirty_files_truncated":
			if omitted, err := strconv.Atoi(val); err == nil && omitted > 0 {
				d.DirtyFilesTruncated = omitted
			}
		}
	}
	if !hasSeparator || d.Code == "" {
		return Diagnostic{}, false
	}
	return d, true
}

func dirtyFileNeedsJSON(f string) bool {
	if !utf8.ValidString(f) || strings.TrimSpace(f) != f {
		return true
	}
	for _, r := range f {
		if r == ',' || r == '"' || r == '\\' || r == '[' || r == ']' || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func formatDirtyFilesHeader(files []string, maxBytes int) (string, int) {
	if len(files) == 0 {
		return "", 0
	}
	if !slices.ContainsFunc(files, dirtyFileNeedsJSON) {
		var b strings.Builder
		included := 0
		for _, f := range files {
			sep := 0
			if included > 0 {
				sep = 2
			}
			if b.Len()+sep+len(f) > maxBytes {
				break
			}
			if included > 0 {
				b.WriteString(", ")
			}
			b.WriteString(f)
			included++
		}
		return b.String(), len(files) - included
	}
	var b strings.Builder
	b.WriteByte('[')
	included := 0
	for _, f := range files {
		encoded, err := json.Marshal(f)
		if err != nil {
			break
		}
		sep := 0
		if included > 0 {
			sep = 1
		}
		if b.Len()+sep+len(encoded)+1 > maxBytes {
			break
		}
		if included > 0 {
			b.WriteByte(',')
		}
		b.Write(encoded)
		included++
	}
	if included == 0 {
		return "", len(files)
	}
	b.WriteByte(']')
	return b.String(), len(files) - included
}

func parseDirtyFilesHeader(val string) ([]string, bool) {
	if strings.HasPrefix(val, "[") {
		var decoded []string
		if err := json.Unmarshal([]byte(val), &decoded); err != nil {
			return nil, false
		}
		return normalizeDirtyFiles(decoded), true
	}
	return normalizeDirtyFiles(strings.Split(val, ",")), true
}
