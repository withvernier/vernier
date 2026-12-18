package hook

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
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

func extractWriteTargets(cmd ShellCommand) (targets []string, opaque bool) {
	for _, r := range cmd.Redirections {
		if r.Writes && r.Target != "" {
			targets = append(targets, r.Target)
		}
	}
	if len(cmd.Args) == 0 {
		return targets, false
	}

	base, args := unwrapFormatterRunner(path.Base(cmd.Args[0]), cmd.Args[1:])

	switch base {
	case "tee":
		targets = append(targets, extractPositionalArgs(args, map[string]bool{"--output-error": true})...)
	case "sed":
		sedTargets, sedOpaque := extractSedWriteTargets(args)
		targets = append(targets, sedTargets...)
		opaque = opaque || sedOpaque
	case "rm", "rmdir":
		targets = append(targets, extractPositionalArgs(args, nil)...)
	case "touch":
		targets = append(targets, extractPositionalArgs(args, map[string]bool{"-d": true, "-t": true, "-r": true, "--date": true, "--reference": true, "--time": true})...)
	case "mkdir":
		targets = append(targets, extractPositionalArgs(args, map[string]bool{"-m": true, "--mode": true, "-Z": true, "--context": true})...)
	case "truncate":
		targets = append(targets, extractPositionalArgs(args, map[string]bool{"-s": true, "-r": true, "--size": true, "--reference": true})...)
	case "mv", "cp", "install", "ln":
		targets = append(targets, extractFileCopyWriteTargets(base, args)...)
	case "chmod", "chown", "chgrp":
		targets = append(targets, extractChmodWriteTargets(args)...)
	case "dd":
		targets = append(targets, extractDDWriteTargets(args)...)
	case "sort":
		targets = append(targets, extractOutputFlagTargets(args, "-o", "--output")...)
	case "gofmt", "goimports":
		targets = append(targets, extractGofmtWriteTargets(args)...)
	case "prettier", "biome", "eslint", "sqlc", "orval":
		fmtTargets, fmtOpaque := extractFormatterWriteTargets(base, args)
		targets = append(targets, fmtTargets...)
		opaque = opaque || fmtOpaque
	case "go":
		if len(args) > 0 && (args[0] == "generate" || args[0] == "fmt") {
			opaque = true
		}
	case "git":
		gitTargets, gitOpaque := extractGitWriteTargets(args)
		targets = append(targets, gitTargets...)
		opaque = opaque || gitOpaque
	case "patch":
		opaque = true
		if pos := extractPositionalArgs(args, map[string]bool{"-p": true, "-i": true, "-o": true, "-r": true, "-d": true, "-b": true, "-B": true, "-F": true, "--strip": true, "--input": true, "--output": true, "--reject-file": true, "--directory": true}); len(pos) > 0 {
			targets = append(targets, pos[0])
		}
	case "sh", "bash", "zsh", "dash", "ash", "ksh":
		opaque = true
	default:
		opaque = opaque || interpreterCommands[base]
	}

	return targets, opaque
}

func extractChmodWriteTargets(args []string) []string {
	hasRef := false
	for _, a := range args {
		if a == "--reference" || strings.HasPrefix(a, "--reference=") {
			hasRef = true
			break
		}
	}
	pos := extractPositionalArgs(args, map[string]bool{"--reference": true, "--from": true})
	if hasRef {
		return pos
	}
	if len(pos) >= 2 {
		return pos[1:]
	}
	return nil
}

func extractDDWriteTargets(args []string) []string {
	var targets []string
	for _, a := range args {
		if strings.HasPrefix(a, "of=") {
			val := strings.TrimPrefix(a, "of=")
			if val != "" && !isDevNull(val) {
				targets = append(targets, val)
			}
		}
	}
	return targets
}

func extractOutputFlagTargets(args []string, shortFlag, longFlag string) []string {
	var targets []string
	for i := 0; i < len(args) && args[i] != "--"; i++ {
		a := args[i]
		if (a == shortFlag || a == longFlag) && i+1 < len(args) {
			targets = append(targets, args[i+1])
			i++
		} else if longFlag != "" && strings.HasPrefix(a, longFlag+"=") {
			targets = append(targets, strings.TrimPrefix(a, longFlag+"="))
		} else if shortFlag != "" && strings.HasPrefix(a, shortFlag) && len(a) > len(shortFlag) {
			targets = append(targets, a[len(shortFlag):])
		}
	}
	return targets
}

func unwrapFormatterRunner(base string, args []string) (string, []string) {
	var rest []string
	if base == "npx" {
		i := 0
		for i < len(args) && slices.Contains([]string{"-y", "--yes", "--no", "--no-install", "-q", "--quiet"}, args[i]) {
			i++
		}
		rest = args[i:]
	} else if base == "pnpm" && len(args) >= 2 && (args[0] == "exec" || args[0] == "dlx") {
		rest = args[1:]
	}
	if len(rest) > 0 && slices.Contains([]string{"prettier", "biome", "eslint", "sqlc", "orval"}, path.Base(rest[0])) {
		return path.Base(rest[0]), rest[1:]
	}
	return base, args
}

func hasFlagBeforeDash(args []string, flags ...string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if slices.Contains(flags, a) {
			return true
		}
	}
	return false
}

func extractGofmtWriteTargets(args []string) []string {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-w" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'w')) {
			return extractPositionalArgs(args, map[string]bool{"-r": true})
		}
	}
	return nil
}

func extractSedWriteTargets(args []string) ([]string, bool) {
	parsed := parseSedArgs(args)
	opaque := parsed.hasFileFlag
	var targets []string
	if parsed.inPlace {
		targets = append(targets, parsed.positional...)
	}
	for _, sc := range parsed.scripts {
		info := inspectSedScript(sc)
		targets = append(targets, info.writeTargets...)
		if info.hasWrite || info.hasExec || info.malformed {
			opaque = true
		}
	}
	return targets, opaque
}

func extractGitWriteTargets(args []string) ([]string, bool) {
	i := 0
	for i < len(args) {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		if a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" {
			i += 2
			continue
		}
		i++
	}
	if i >= len(args) {
		return nil, false
	}
	sub := args[i]
	rest := args[i+1:]

	var targets []string
	for j := 0; j < len(rest); j++ {
		if rest[j] == "--" {
			break
		}
		if rest[j] == "--output" && j+1 < len(rest) {
			targets = append(targets, rest[j+1])
			j++
		} else if strings.HasPrefix(rest[j], "--output=") {
			targets = append(targets, strings.TrimPrefix(rest[j], "--output="))
		}
	}

	switch sub {
	case "rm", "mv":
		return append(targets, extractPositionalArgs(rest, nil)...), false
	case "restore":
		return append(targets, extractPositionalArgs(rest, map[string]bool{"-s": true, "--source": true})...), false
	case "checkout":
		for idx, a := range rest {
			if a == "--" && idx+1 < len(rest) {
				return append(targets, rest[idx+1:]...), false
			}
		}
		// Catch direct file checkout of protected paths without `--`.
		for _, a := range rest {
			if !strings.HasPrefix(a, "-") && IsProtectedContractPath(a) {
				targets = append(targets, a)
			}
		}
		return targets, false
	case "apply":
		return targets, true
	default:
		return targets, false
	}
}

func extractPositionalArgs(args []string, valueFlags map[string]bool) []string {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			if valueFlags != nil && valueFlags[a] && i+1 < len(args) {
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return pos
}

func extractPositionalAndTargetDir(args []string, valueFlags map[string]bool) ([]string, string) {
	var pos []string
	var targetDir string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if a == "-t" || a == "--target-directory" {
			if i+1 < len(args) {
				targetDir = args[i+1]
				i++
			}
			continue
		}
		if strings.HasPrefix(a, "-t") && len(a) > 2 {
			targetDir = a[2:]
			continue
		}
		if strings.HasPrefix(a, "--target-directory=") {
			targetDir = strings.TrimPrefix(a, "--target-directory=")
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			if valueFlags != nil && valueFlags[a] && i+1 < len(args) {
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return pos, targetDir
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

func extractFileCopyWriteTargets(base string, args []string) []string {
	valueFlags := map[string]bool{"-S": true, "--suffix": true, "--backup": true}
	if base == "cp" || base == "install" {
		valueFlags["-m"], valueFlags["--mode"], valueFlags["-o"], valueFlags["--owner"], valueFlags["-g"], valueFlags["--group"] = true, true, true, true, true, true
	}
	pos, targetDir := extractPositionalAndTargetDir(args, valueFlags)
	var targets []string
	if base == "mv" {
		targets = append(targets, pos...)
	}
	if targetDir != "" {
		targets = append(targets, targetDir)
		for _, src := range pos {
			targets = append(targets, joinDestPath(src, targetDir))
		}
		return targets
	}
	if len(pos) >= 2 {
		dst := pos[len(pos)-1]
		if base != "mv" {
			targets = append(targets, dst)
		}
		if len(pos) > 2 || strings.HasSuffix(dst, "/") {
			for _, src := range pos[:len(pos)-1] {
				targets = append(targets, joinDestPath(src, dst))
			}
		}
	} else if base == "ln" && len(pos) == 1 {
		targets = append(targets, path.Base(pos[0]))
	}
	return targets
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
