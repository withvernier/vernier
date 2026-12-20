package hook

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

func checkImplementWrites(cmd ShellCommand, workDir string, allowedPaths []string) (PolicyDecision, bool) {
	targets, opaque := extractWriteTargets(cmd)

	// Pass 1: Always prioritize protected contract path denials over generic scope denials.
	for _, rawTarget := range targets {
		rel, escapes := resolveTargetPath(rawTarget, workDir)
		if !escapes && IsProtectedContractPath(rel) {
			if !pathAllowedByScope(rel, allowedPaths) {
				return deny(RuleProtectedContractPath, fmt.Sprintf("mutation of protected contract path %q is not allowed without explicit scope approval", rel)), true
			}
		}
	}

	// Pass 2: Enforce workspace and AllowedPaths write scope when configured.
	if len(allowedPaths) > 0 {
		for _, rawTarget := range targets {
			rel, escapes := resolveTargetPath(rawTarget, workDir)
			if escapes {
				return deny(RuleWriteScopeDenied, fmt.Sprintf("write target %q escapes workspace boundary", rawTarget)), true
			}
			if !pathAllowedByScope(rel, allowedPaths) {
				return deny(RuleWriteScopeDenied, fmt.Sprintf("write target %q is outside allowed write scope", rel)), true
			}
		}
	}

	if opaque {
		if dec, denied := checkOpaqueMutatorProtectedMentions(cmd, workDir, allowedPaths); denied {
			return dec, true
		}
	}

	return PolicyDecision{}, false
}

func checkOpaqueMutatorProtectedMentions(cmd ShellCommand, workDir string, allowedPaths []string) (PolicyDecision, bool) {
	for _, arg := range cmd.Args[1:] {
		for _, tok := range splitInlineScriptTokens(arg) {
			if tok == "" {
				continue
			}
			rel, escapes := resolveTargetPath(tok, workDir)
			if !escapes && IsProtectedContractPath(rel) {
				if !pathAllowedByScope(rel, allowedPaths) {
					return deny(RuleProtectedContractPath, fmt.Sprintf("opaque command references protected contract path %q without explicit scope approval", rel)), true
				}
			}
			lower := strings.ToLower(tok)
			if strings.Contains(lower, "openspec/architecture.yaml") ||
				strings.HasPrefix(lower, "openspec/") ||
				strings.HasPrefix(lower, "docs/adr/") ||
				strings.Contains(lower, "/openspec/architecture.yaml") ||
				strings.Contains(lower, "/docs/adr/") {
				if !pathAllowedByScope(rel, allowedPaths) {
					return deny(RuleProtectedContractPath, fmt.Sprintf("opaque command references protected contract path %q", tok)), true
				}
			}
		}
	}
	return PolicyDecision{}, false
}

func resolveTargetPath(rawTarget, workDir string) (rel string, escapes bool) {
	norm := NormalizeTokenPath(rawTarget)
	if norm == "" {
		return "", false
	}
	if strings.HasPrefix(norm, "~/") || norm == "~" {
		return norm, true
	}
	if strings.HasPrefix(norm, "/") {
		if workDir != "" {
			cleanWork := filepath.Clean(workDir)
			cleanTarget := filepath.Clean(norm)
			r, err := filepath.Rel(cleanWork, cleanTarget)
			if err == nil && r != ".." && !strings.HasPrefix(r, "../") && !filepath.IsAbs(r) {
				return filepath.ToSlash(r), false
			}
		}
		return norm, true
	}
	if norm == ".." || strings.HasPrefix(norm, "../") {
		return norm, true
	}
	return norm, false
}

func pathAllowedByScope(relPath string, allowedPaths []string) bool {
	if len(allowedPaths) == 0 {
		return false
	}
	lowerRel := strings.ToLower(strings.TrimSuffix(path.Clean(relPath), "/"))
	for _, entry := range allowedPaths {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		isDir := strings.HasSuffix(trimmed, "/")
		cleaned := strings.ToLower(path.Clean(strings.TrimSuffix(trimmed, "/")))
		if cleaned == "." {
			return true
		}
		if isDir {
			if lowerRel == cleaned || strings.HasPrefix(lowerRel, cleaned+"/") {
				return true
			}
		} else {
			if lowerRel == cleaned {
				return true
			}
		}
	}
	return false
}

func extractPerimeterCandidates(arg string) []string {
	out := make([]string, 0, 6)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		out = append(out, s)
		if trimmed := strings.TrimLeft(s, "><@"); trimmed != "" && trimmed != s {
			out = append(out, trimmed)
		}
	}
	add(arg)
	if idx := strings.IndexByte(arg, '='); idx >= 0 && idx+1 < len(arg) {
		add(arg[idx+1:])
	}
	if idx := strings.LastIndexByte(arg, '='); idx >= 0 && idx+1 < len(arg) {
		add(arg[idx+1:])
	}
	if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && len(arg) > 2 {
		add(arg[2:])
	}
	if strings.HasPrefix(strings.ToLower(arg), "file://") {
		add(arg[len("file://"):])
	}
	if idx := strings.IndexByte(arg, ':'); idx >= 0 && idx+1 < len(arg) && !strings.Contains(arg[:idx], "/") {
		add(arg[idx+1:])
	}
	return out
}

func checkCommandHarnessPerimeter(cmd ShellCommand) (string, bool) {
	if reason, blocked := checkOperatorCtxShellCommand(cmd); blocked {
		return reason, true
	}
	for _, r := range cmd.Redirections {
		if !r.Writes {
			continue
		}
		if reason, blocked := CheckHarnessPerimeterPath(r.Target); blocked {
			return reason, true
		}
		if r.Raw != r.Target {
			if reason, blocked := CheckHarnessPerimeterPath(r.Raw); blocked {
				return reason, true
			}
		}
	}
	if len(cmd.Args) <= 1 {
		return "", false
	}
	base := path.Base(cmd.Args[0])
	if base == "git" {
		return checkGitHarnessPerimeter(cmd.Args[1:])
	}
	if isCtxAgentCommand(cmd.Args) || simpleReadOnlyCommands[base] {
		return "", false
	}
	if reason, blocked := checkFileCopyPerimeter(base, cmd.Args[1:]); blocked {
		return reason, true
	}
	if base == "sed" {
		if reason, blocked := checkSedHarnessPerimeter(cmd.Args[1:]); blocked {
			return reason, true
		}
	}
	scanInline := interpreterCommands[base] || isShellBinary(base)
	for _, arg := range cmd.Args[1:] {
		for _, cand := range extractPerimeterCandidates(arg) {
			if reason, blocked := CheckHarnessPerimeterPath(cand); blocked {
				return reason, true
			}
		}
		if scanInline {
			for _, frag := range splitInlineScriptTokens(arg) {
				for _, cand := range extractPerimeterCandidates(frag) {
					if reason, blocked := CheckHarnessPerimeterPath(cand); blocked {
						return reason, true
					}
				}
			}
		}
	}
	return "", false
}

func checkSedHarnessPerimeter(args []string) (string, bool) {
	parsed := parseSedArgs(args)
	for _, p := range append(append([]string(nil), parsed.positional...), parsed.scriptFiles...) {
		if reason, blocked := CheckHarnessPerimeterPath(p); blocked {
			return reason, true
		}
	}
	for _, sc := range parsed.scripts {
		info := inspectSedScript(sc)
		for _, t := range append(append([]string(nil), info.writeTargets...), info.readTargets...) {
			if reason, blocked := CheckHarnessPerimeterPath(t); blocked {
				return reason, true
			}
		}
		for _, body := range info.execBodies {
			for _, frag := range splitInlineScriptTokens(body) {
				for _, cand := range extractPerimeterCandidates(frag) {
					if reason, blocked := CheckHarnessPerimeterPath(cand); blocked {
						return reason, true
					}
				}
			}
		}
	}
	return "", false
}

func joinDestPath(src, dstDir string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(src), "\\", "/"))
	if base == "" || base == "." || base == "/" {
		return dstDir
	}
	return path.Join(strings.ReplaceAll(strings.TrimSpace(dstDir), "\\", "/"), base)
}

func checkJoinedDestinationPerimeter(src, dst string) (string, bool) {
	if reason, blocked := CheckHarnessPerimeterPath(dst); blocked {
		return reason, true
	}
	return CheckHarnessPerimeterPath(joinDestPath(src, dst))
}

func checkFileCopyPerimeter(base string, args []string) (string, bool) {
	var valueFlags map[string]bool
	switch base {
	case "cp", "install":
		valueFlags = map[string]bool{"-S": true, "--suffix": true, "--backup": true, "-m": true, "--mode": true, "-o": true, "--owner": true, "-g": true, "--group": true}
	case "mv", "ln":
		valueFlags = map[string]bool{"-S": true, "--suffix": true, "--backup": true}
	default:
		return "", false
	}
	pos, targetDir := extractPositionalAndTargetDir(args, valueFlags)
	if targetDir != "" {
		if reason, blocked := CheckHarnessPerimeterPath(targetDir); blocked {
			return reason, true
		}
		for _, src := range pos {
			if reason, blocked := checkJoinedDestinationPerimeter(src, targetDir); blocked {
				return reason, true
			}
		}
		return "", false
	}
	if len(pos) >= 2 {
		dst := pos[len(pos)-1]
		for _, src := range pos[:len(pos)-1] {
			if reason, blocked := checkJoinedDestinationPerimeter(src, dst); blocked {
				return reason, true
			}
		}
	}
	return "", false
}
