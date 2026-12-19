// Package codexrules builds and compares the managed block shared by the CLI and Desk.
package codexrules

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
)

const (
	beginMarker = "# BEGIN vrn-agent managed rules"
	endMarker   = "# END vrn-agent managed rules"
)

// ManagedBlock returns the expected rules, including local binaries when home is set.
func ManagedBlock(home string) []byte {
	var b strings.Builder
	b.WriteString(beginMarker + "\n")
	b.WriteString("# Managed by ctx: allow non-interactive vrn agent commands without confirmation\n")
	b.WriteString(`prefix_rule(pattern=["vrn", "agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["./bin/vrn", "agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["/usr/local/bin/vrn", "agent"], decision="allow")` + "\n")
	if strings.TrimSpace(home) != "" {
		localVrn := filepath.ToSlash(filepath.Join(home, ".local/bin/vrn"))
		fmt.Fprintf(&b, "prefix_rule(pattern=[%q, \"agent\"], decision=\"allow\")\n", localVrn)
	}
	b.WriteString(`prefix_rule(pattern=["vrn-agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["./bin/vrn-agent"], decision="allow")` + "\n")
	b.WriteString(`prefix_rule(pattern=["/usr/local/bin/vrn-agent"], decision="allow")` + "\n")
	if strings.TrimSpace(home) != "" {
		localAgent := filepath.ToSlash(filepath.Join(home, ".local/bin/vrn-agent"))
		fmt.Fprintf(&b, "prefix_rule(pattern=[%q], decision=\"allow\")\n", localAgent)
	}
	b.WriteString(endMarker + "\n")
	return []byte(b.String())
}

// Evaluate reports the status, SHA-256 of the current block (or whole file
// without paired markers), and file contents to use for a forced update.
func Evaluate(existing, managedBlock []byte) (status string, actualSHA string, merged []byte) {
	text := string(existing)
	start, end := strings.Index(text, beginMarker), strings.Index(text, endMarker)
	marked := start >= 0 && end > start
	if marked {
		end += len(endMarker)
		if end < len(text) && text[end] == '\r' {
			end++
		}
		if end < len(text) && text[end] == '\n' {
			end++
		}
	} else {
		start, end = 0, len(text)
	}
	current := existing[start:end]
	actualSHA = fmt.Sprintf("%x", sha256.Sum256(current))
	if bytes.Equal(current, managedBlock) {
		return "up_to_date", actualSHA, existing
	}

	var out bytes.Buffer
	out.Write(existing[:start])
	out.Write(managedBlock)
	if marked {
		out.Write(existing[end:])
		return "drifted", actualSHA, out.Bytes()
	}

	// Legacy files only retain unrelated single-line prefix rules.
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "prefix_rule(") && !strings.Contains(trimmed, "vrn-agent") && !strings.Contains(trimmed, `"vrn", "agent"`) {
			if out.Len() == len(managedBlock) {
				out.WriteByte('\n')
			}
			out.WriteString(line)
			out.WriteByte('\n')
		}
	}
	return "drifted", actualSHA, out.Bytes()
}
