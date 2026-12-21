package mergediag

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxLogBytes applies both before and after the caller scrubs the artifact.
const MaxLogBytes = 128 << 10

// HasArtifact reports whether this failure contains evidence worth saving.
func (d Diagnostic) HasArtifact() bool {
	switch d.Code {
	case CheckFailed, MutationFailed:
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
		fmt.Fprintf(&b, "command: %s\n", SingleLine(d.Command, 500))
	}
	if d.Index > 0 && d.Total > 0 {
		fmt.Fprintf(&b, "check: %d/%d\n", d.Index, d.Total)
	}
	if d.Code == CheckFailed {
		fmt.Fprintf(&b, "exit_code: %d\n", d.ExitCode)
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
	if len(d.DirtyFiles) > 0 {
		fmt.Fprintf(&b, "dirty_files: %s\n", strings.Join(d.DirtyFiles, ", "))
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
		raw = fmt.Sprintf("A4 %s: scenario=%s exit_code=%d tree_sha=%s", d.Code, scenario, d.ExitCode, d.TreeSHA)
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
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "--- output ---" {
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
		case "commit_sha":
			d.CommitSHA = val
		case "tree_sha":
			d.TreeSHA = val
		case "first_failure":
			d.FirstFailure = val
		case "dirty_files":
			if val != "" {
				d.DirtyFiles = normalizeDirtyFiles(strings.Split(val, ","))
			}
		}
	}
	if d.Code == "" {
		return Diagnostic{}, false
	}
	return d, true
}
