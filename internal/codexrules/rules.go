// Package codexrules builds and compares the managed block shared by the CLI and Desk.
package codexrules

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	beginMarker = "# BEGIN vrn-agent managed rules"
	endMarker   = "# END vrn-agent managed rules"
)

var (
	lookPathFn   = exec.LookPath
	executableFn = os.Executable
)

// ManagedBlock returns the expected rules, including local and discovered binaries.
func ManagedBlock(home string) []byte {
	var b strings.Builder
	b.WriteString(beginMarker + "\n")
	b.WriteString("# Managed by ctx: allow non-interactive vrn agent commands without confirmation\n")

	vrnPaths := []string{"vrn", "./bin/vrn", "/usr/local/bin/vrn"}
	if strings.TrimSpace(home) != "" {
		vrnPaths = append(vrnPaths, filepath.ToSlash(filepath.Join(home, ".local/bin/vrn")))
	}
	vrnPaths = appendUniquePaths(vrnPaths, discoverBinaryPaths("vrn"))
	for _, p := range vrnPaths {
		fmt.Fprintf(&b, "prefix_rule(pattern=[%q, \"agent\"], decision=\"allow\")\n", p)
	}

	agentPaths := []string{"vrn-agent", "./bin/vrn-agent", "/usr/local/bin/vrn-agent"}
	if strings.TrimSpace(home) != "" {
		agentPaths = append(agentPaths, filepath.ToSlash(filepath.Join(home, ".local/bin/vrn-agent")))
	}
	agentPaths = appendUniquePaths(agentPaths, discoverBinaryPaths("vrn-agent"))
	for _, p := range agentPaths {
		fmt.Fprintf(&b, "prefix_rule(pattern=[%q], decision=\"allow\")\n", p)
	}

	b.WriteString(endMarker + "\n")
	return []byte(b.String())
}

func discoverBinaryPaths(name string) []string {
	var found []string
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.ToSlash(p)
		for _, existing := range found {
			if existing == p {
				return
			}
		}
		found = append(found, p)
	}
	if p, err := lookPathFn(name); err == nil {
		add(p)
	}
	if exe, err := executableFn(); err == nil {
		base := strings.TrimSuffix(filepath.Base(exe), ".exe")
		if base == name {
			add(exe)
		}
	}
	return found
}

func appendUniquePaths(base, extra []string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	for _, p := range base {
		seen[p] = struct{}{}
	}
	for _, p := range extra {
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		base = append(base, p)
	}
	return base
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
