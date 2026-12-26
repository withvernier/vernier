package hook

import (
	"path"
	"slices"
	"strings"
)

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
		if len(args) > 0 && (args[0] == "generate" || args[0] == "fmt" || args[0] == "fix" || args[0] == "get" ||
			(args[0] == "mod" && len(args) >= 2 && slices.Contains([]string{"tidy", "edit", "vendor", "init"}, args[1]))) {
			opaque = true
		}
	case "bun":
		if len(args) > 0 && slices.Contains([]string{"add", "remove", "rm", "install", "i", "update", "pm", "run", "x", "link", "unlink"}, args[0]) {
			opaque = true
		}
	case "npm", "pnpm", "yarn":
		if len(args) > 0 && slices.Contains([]string{"install", "i", "ci", "add", "remove", "rm", "uninstall", "update", "up", "dedupe", "prune", "run", "exec", "dlx", "pkg"}, args[0]) {
			opaque = true
		}
	case "make", "cargo", "uv", "poetry", "pip", "pip3":
		opaque = true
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
	switch {
	case base == "npx":
		i := 0
		for i < len(args) && slices.Contains([]string{"-y", "--yes", "--no", "--no-install", "-q", "--quiet"}, args[i]) {
			i++
		}
		rest = args[i:]
	case base == "bunx":
		i := 0
		for i < len(args) && slices.Contains([]string{"-y", "--yes", "--bun"}, args[i]) {
			i++
		}
		rest = args[i:]
	case base == "bun" && len(args) >= 2 && args[0] == "x":
		rest = args[1:]
	case base == "pnpm" && len(args) >= 2 && (args[0] == "exec" || args[0] == "dlx"):
		rest = args[1:]
	}
	if len(rest) > 0 && slices.Contains([]string{"prettier", "biome", "eslint", "sqlc", "orval"}, path.Base(rest[0])) {
		return path.Base(rest[0]), rest[1:]
	}
	return base, args
}

// extractAddedSecretScanText limits unified-diff / apply_patch secret scanning
// to added (+) lines so deleting a secret or touching surrounding context lines
// does not trigger false positives. Plain file writes are returned unchanged.
func extractAddedSecretScanText(payload string) string {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return ""
	}
	isPatch := strings.Contains(trimmed, "*** Begin Patch") ||
		(strings.Contains(trimmed, "\n@@ ") && (strings.Contains(trimmed, "\n+++ ") || strings.Contains(trimmed, "\n--- "))) ||
		(strings.HasPrefix(trimmed, "--- ") && strings.Contains(trimmed, "\n+++ "))
	if !isPatch {
		return payload
	}
	var added []string
	for line := range strings.SplitSeq(payload, "\n") {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "***") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			added = append(added, line[1:])
		}
	}
	return strings.Join(added, "\n")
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

func extractFormatterWriteTargets(base string, args []string) ([]string, bool) {
	switch base {
	case "prettier":
		if !hasFlagBeforeDash(args, "-w", "--write") {
			return nil, false
		}
		pos := extractPositionalArgs(args, map[string]bool{"--config": true, "--ignore-path": true, "--parser": true, "--tab-width": true, "--print-width": true, "--plugin": true, "--cache-location": true, "--loglevel": true, "--stdin-filepath": true})
		return pos, len(pos) == 0
	case "biome":
		if !hasFlagBeforeDash(args, "--write", "--apply", "--apply-unsafe") {
			return nil, false
		}
		pos := extractPositionalArgs(args, map[string]bool{"--config-path": true, "--stdin-file-path": true, "--diagnostic-level": true, "--max-diagnostics": true, "--reporter": true, "--since": true})
		if len(pos) > 0 {
			if pos[0] != "format" && pos[0] != "check" && pos[0] != "lint" && pos[0] != "migrate" {
				return nil, false
			}
			pos = pos[1:]
		}
		return pos, len(pos) == 0
	case "eslint":
		targets := extractOutputFlagTargets(args, "-o", "--output-file")
		if !hasFlagBeforeDash(args, "--fix") {
			return targets, false
		}
		pos := extractPositionalArgs(args, map[string]bool{"-c": true, "--config": true, "--ext": true, "-f": true, "--format": true, "-o": true, "--output-file": true, "--fix-type": true, "--ignore-path": true, "--cache-location": true, "--parser": true, "--rule": true, "--plugin": true, "--max-warnings": true})
		return append(targets, pos...), len(pos) == 0
	case "sqlc":
		pos := extractPositionalArgs(args, map[string]bool{"-f": true, "--file": true})
		return nil, len(pos) > 0 && pos[0] == "generate"
	case "orval":
		if hasFlagBeforeDash(args, "-h", "--help", "-V", "--version") {
			return nil, false
		}
		return extractOutputFlagTargets(args, "-o", "--output"), true
	}
	return nil, false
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
