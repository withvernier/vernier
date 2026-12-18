package agentcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func isManagedReferenceRelPath(rel string) bool {
	if !strings.HasSuffix(rel, ".md") {
		return false
	}
	return strings.HasPrefix(rel, ".gemini/config/skills/vernier/references/") ||
		strings.HasPrefix(rel, ".codex/skills/vernier/references/")
}

func envForRelPath(rel string) string {
	if strings.HasPrefix(rel, ".gemini/") {
		return "agy"
	}
	return "codex"
}

func pruneStaleReference(absHome, rel, lastSHA string, dryRun, force bool) (*setupFileReport, string, error) {
	full, err := ensureSafePath(absHome, rel)
	if err != nil {
		return nil, "", err
	}
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, lastSHA, err
	}
	if !info.Mode().IsRegular() {
		return nil, lastSHA, nil
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return nil, lastSHA, err
	}
	actualSHA := sha256Hex(raw)
	env := envForRelPath(rel)
	if force || (lastSHA != "" && actualSHA == lastSHA) {
		if !dryRun {
			if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, lastSHA, err
			}
		}
		return &setupFileReport{
			Env:          env,
			Kind:         "reference",
			Path:         full,
			Status:       "pruned",
			ActualSHA256: actualSHA,
		}, "", nil
	}
	return &setupFileReport{
		Env:           env,
		Kind:          "reference",
		Path:          full,
		Status:        "drifted",
		ActualSHA256:  actualSHA,
		LocalConflict: true,
		Hint:          "устаревший справочник изменён локально; удалите вручную или выполните с --force",
	}, lastSHA, nil
}

func loadSetupManifest(path string) (map[string]string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: путь manifest занят не обычным файлом", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]string{}, nil
	}
	var doc setupStateManifest
	if err := json.Unmarshal(trimmed, &doc); err == nil && doc.Files != nil {
		return doc.Files, nil
	}
	var flat map[string]string
	if err := json.Unmarshal(trimmed, &flat); err == nil && flat != nil {
		return flat, nil
	}
	return map[string]string{}, nil
}

func saveSetupManifest(path string, files map[string]string) error {
	doc := setupStateManifest{
		Version: setupManifestVersion,
		Files:   files,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return atomicWriteFile(path, raw, 0o644)
}

// formatCompactDiff produces a concise, bounded line-level diff preview between local and embedded content.
func formatCompactDiff(localContent, embeddedContent, label string) string {
	a := splitLines(localContent)
	b := splitLines(embeddedContent)

	type diffOp struct {
		kind byte // ' ', '-', '+'
		line string
	}

	// Use LCS for reasonably sized files, falling back to simple prefix/suffix diff for very large inputs.
	var ops []diffOp
	if len(a)*len(b) <= 250000 {
		m, n := len(a), len(b)
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if a[i] == b[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m && j < n {
			if a[i] == b[j] {
				ops = append(ops, diffOp{' ', a[i]})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				ops = append(ops, diffOp{'-', a[i]})
				i++
			} else {
				ops = append(ops, diffOp{'+', b[j]})
				j++
			}
		}
		for ; i < m; i++ {
			ops = append(ops, diffOp{'-', a[i]})
		}
		for ; j < n; j++ {
			ops = append(ops, diffOp{'+', b[j]})
		}
	} else {
		for _, line := range a {
			ops = append(ops, diffOp{'-', line})
		}
		for _, line := range b {
			ops = append(ops, diffOp{'+', line})
		}
	}

	const maxLines = 80
	const ctxRadius = 2
	changed := make([]bool, len(ops))
	for i, op := range ops {
		if op.kind != ' ' {
			lo := max(0, i-ctxRadius)
			hi := min(len(ops)-1, i+ctxRadius)
			for k := lo; k <= hi; k++ {
				changed[k] = true
			}
		}
	}

	var out strings.Builder
	fmt.Fprintf(&out, "--- local/%s\n+++ embedded/%s\n", label, label)
	written := 0
	inHunk := false
	for i, op := range ops {
		if !changed[i] {
			inHunk = false
			continue
		}
		if !inHunk {
			if written > 0 {
				out.WriteString("...\n")
			}
			inHunk = true
		}
		if written >= maxLines {
			out.WriteString("... (truncated)\n")
			break
		}
		out.WriteByte(op.kind)
		out.WriteString(op.line)
		out.WriteByte('\n')
		written++
	}
	return strings.TrimRight(out.String(), "\n")
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return []string{""}
	}
	return strings.Split(norm, "\n")
}

// evaluateCodexRules compares the managed rules block (preserving third-party rules outside markers).
// Returns status ("up_to_date" or "drifted"), actualSHA of the compared block/file, and the merged content for --force.
func evaluateCodexRules(existing, managedBlock []byte) (status string, actualSHA string, merged []byte) {
	expectedSHA := sha256Hex(managedBlock)
	text := string(existing)

	beginIdx := strings.Index(text, codexRulesBeginMarker)
	endIdx := strings.Index(text, codexRulesEndMarker)
	if beginIdx >= 0 && endIdx > beginIdx {
		endLineEnd := endIdx + len(codexRulesEndMarker)
		if endLineEnd < len(text) && text[endLineEnd] == '\r' {
			endLineEnd++
		}
		if endLineEnd < len(text) && text[endLineEnd] == '\n' {
			endLineEnd++
		}
		currentBlock := []byte(text[beginIdx:endLineEnd])
		actualSHA = sha256Hex(currentBlock)
		if actualSHA == expectedSHA {
			return "up_to_date", actualSHA, existing
		}
		var out bytes.Buffer
		out.WriteString(text[:beginIdx])
		out.Write(managedBlock)
		out.WriteString(text[endLineEnd:])
		return "drifted", actualSHA, out.Bytes()
	}

	actualSHA = sha256Hex(existing)
	if actualSHA == expectedSHA {
		return "up_to_date", actualSHA, existing
	}

	// Preserve unrelated third-party prefix_rule lines when updating with --force.
	var preserved []string
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "prefix_rule(") && !strings.Contains(trimmed, "vrn-agent") && !strings.Contains(trimmed, `"vrn", "agent"`) {
			preserved = append(preserved, line)
		}
	}
	var out bytes.Buffer
	out.Write(managedBlock)
	if len(preserved) > 0 {
		out.WriteByte('\n')
		for _, line := range preserved {
			out.WriteString(line + "\n")
		}
	}
	return "drifted", actualSHA, out.Bytes()
}

func codexRulesAllowsCtxAgent(data []byte) bool {
	for line := range strings.SplitSeq(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "prefix_rule(") &&
			(strings.Contains(trimmed, `"vrn-agent"`) || strings.Contains(trimmed, `"vrn", "agent"`) || strings.Contains(trimmed, `/vrn", "agent"`)) &&
			strings.Contains(trimmed, `decision="allow"`) {
			return true
		}
	}
	return false
}

// codexRulesAllowsBareCtx reports whether vrn.rules grants decision="allow" to bare `vrn`
// (without the "agent" subcommand), which would permit operator-only commands without approval.
func codexRulesAllowsBareCtx(data []byte) bool {
	for line := range strings.SplitSeq(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "prefix_rule(") || !strings.Contains(trimmed, `decision="allow"`) {
			continue
		}
		start := strings.Index(trimmed, "pattern=[")
		if start < 0 {
			continue
		}
		rest := trimmed[start+len("pattern=["):]
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			continue
		}
		inside := strings.TrimSpace(rest[:end])
		// Single-element pattern matching `vrn`, `./bin/vrn`, `/.../ctx`.
		if !strings.Contains(inside, ",") {
			unq := strings.Trim(inside, `"'`)
			if filepath.Base(unq) == "vrn" {
				return true
			}
		}
	}
	return false
}
