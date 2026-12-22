package hook

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// Inline interpreter call classification: 1=unverifiable, 2=arg0, 3=arg0&arg1, 4=arg1.
var scriptMutatorCalls = map[string]uint8{
	"system": 1, "popen": 1, "execSync": 1, "execFileSync": 1, "spawnSync": 1, "spawn": 1, "exec": 1, "shell_exec": 1, "passthru": 1, "proc_open": 1, "execute": 1, "chdir": 1,
	"subprocess.run": 1, "subprocess.Popen": 1, "subprocess.call": 1, "subprocess.check_call": 1, "subprocess.check_output": 1,
	"writeFileSync": 2, "writeFile": 2, "appendFileSync": 2, "appendFile": 2, "createWriteStream": 2, "unlinkSync": 2, "unlink": 2, "rmSync": 2, "rmdirSync": 2, "rmdir": 2,
	"mkdirSync": 2, "mkdir": 2, "makedirs": 2, "truncateSync": 2, "truncate": 2, "chmodSync": 2, "chmod": 2, "chownSync": 2, "chown": 2, "openSync": 2, "remove": 2, "rmtree": 2,
	"file_put_contents": 2, "writeTextFile": 2, "writeTextFileSync": 2, "File.write": 2, "IO.write": 2, "Bun.write": 2, "fs.write": 2, "File.delete": 2, "os.open": 2,
	"fs.rm": 2, "promises.rm": 2,
	"rename": 3, "renameSync": 3, "move": 3, "os.replace": 3,
	"copy": 4, "copy2": 4, "copyfile": 4, "copytree": 4, "copyFile": 4, "copyFileSync": 4, "cpSync": 4, "symlink": 4, "link": 4, "linkSync": 4, "fs.cp": 4, "promises.cp": 4,
}

func applyCommandDirFlags(cmd ShellCommand, state shellDirState) shellDirState {
	if len(cmd.Args) < 2 {
		return state
	}
	base, flag := path.Base(cmd.Args[0]), "-C"
	if base == "patch" {
		flag = "-d"
	} else if base != "git" {
		return state
	}
	for i := 1; i < len(cmd.Args); i++ {
		a := cmd.Args[i]
		if a == "--" || (base == "git" && (!strings.HasPrefix(a, "-") || a == "-")) {
			break
		}
		switch {
		case (a == flag || (base == "patch" && a == "--directory")) && i+1 < len(cmd.Args):
			state.cdTo(cmd.Args[i+1])
			i++
		case strings.HasPrefix(a, flag) && len(a) > 2:
			state.cdTo(a[2:])
		case base == "patch" && strings.HasPrefix(a, "--directory="):
			state.cdTo(strings.TrimPrefix(a, "--directory="))
		case base == "git" && (a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace"):
			i++
		}
	}
	return state
}

func checkImplementWrites(cmd ShellCommand, dirState shellDirState, allowedPaths []string) (PolicyDecision, bool) {
	state := applyCommandDirFlags(cmd, dirState)
	targets, opaque := extractWriteTargets(cmd)
	for _, rawTarget := range targets {
		if rel, escapes := resolveTargetPathInState(rawTarget, state); !escapes && IsProtectedContractPath(rel) && !pathAllowedByScope(rel, allowedPaths) {
			return deny(RuleProtectedContractPath, fmt.Sprintf("mutation of protected contract path %q is not allowed without explicit scope approval", rel)), true
		}
	}
	if opaque {
		if dec, denied := checkOpaqueMutatorProtectedMentions(cmd, state, allowedPaths); denied {
			return dec, true
		}
	}
	if len(allowedPaths) == 0 {
		return PolicyDecision{}, false
	}
	if dec, denied := checkScopedTargets("", targets, state, allowedPaths); denied || !opaque {
		return dec, denied
	}
	return checkOpaqueMutatorScope(cmd, state, targets, allowedPaths)
}

func checkScopedTargets(prefix string, targets []string, state shellDirState, allowedPaths []string) (PolicyDecision, bool) {
	label := "write target"
	if prefix != "" {
		label = "opaque " + prefix + " write target"
	}
	for _, rawTarget := range targets {
		if rel, escapes := resolveTargetPathInState(rawTarget, state); escapes {
			return deny(RuleWriteScopeDenied, fmt.Sprintf("%s %q escapes workspace boundary", label, rawTarget)), true
		} else if !pathAllowedByScope(rel, allowedPaths) {
			return deny(RuleWriteScopeDenied, fmt.Sprintf("%s %q is outside allowed write scope", label, rel)), true
		}
	}
	return PolicyDecision{}, false
}

func checkOpaqueMutatorProtectedMentions(cmd ShellCommand, state shellDirState, allowedPaths []string) (PolicyDecision, bool) {
	for _, arg := range cmd.Args[1:] {
		for _, tok := range splitInlineScriptTokens(arg) {
			rel, escapes := resolveTargetPathInState(tok, state)
			if pathAllowedByScope(rel, allowedPaths) {
				continue
			}
			if !escapes && IsProtectedContractPath(rel) {
				return deny(RuleProtectedContractPath, fmt.Sprintf("opaque command references protected contract path %q without explicit scope approval", rel)), true
			}
			if l := strings.ToLower(tok); strings.Contains(l, "openspec/architecture.yaml") || strings.HasPrefix(l, "openspec/") || strings.HasPrefix(l, "docs/adr/") || strings.Contains(l, "/docs/adr/") {
				return deny(RuleProtectedContractPath, fmt.Sprintf("opaque command references protected contract path %q", tok)), true
			}
		}
	}
	return PolicyDecision{}, false
}

func checkOpaqueMutatorScope(cmd ShellCommand, state shellDirState, explicitTargets, allowedPaths []string) (PolicyDecision, bool) {
	if len(cmd.Args) == 0 {
		return PolicyDecision{}, false
	}
	base, args := path.Base(cmd.Args[0]), cmd.Args[1:]
	_, dirEscapes := resolveTargetPathInState(".", state)
	unrestricted := pathAllowedByScope(".", allowedPaths) && !dirEscapes
	switch {
	case base == "git", base == "patch":
		ro := (base == "git" && hasFlagBeforeDash(args, "--check", "--stat", "--numstat", "--summary") && !hasFlagBeforeDash(args, "--apply")) ||
			(base == "patch" && (hasFlagBeforeDash(args, "--dry-run") || len(explicitTargets) > 0))
		if !ro && !unrestricted {
			return deny(RuleWriteScopeDenied, fmt.Sprintf("opaque patch command %q may write outside allowed write scope", base)), true
		}
	case base == "sed":
		parsed := parseSedArgs(args)
		if parsed.hasFileFlag {
			return deny(RuleWriteScopeDenied, "opaque sed -f script cannot be verified against allowed write scope"), true
		}
		for _, sc := range parsed.scripts {
			if info := inspectSedScript(sc); info.hasExec || info.malformed {
				return deny(RuleWriteScopeDenied, "opaque sed script cannot be verified against allowed write scope"), true
			}
		}
	case isShellBinary(base):
		pos := extractPositionalArgs(args, map[string]bool{"-o": true, "+o": true})
		if hasFlagBeforeDash(args, "-s") || len(pos) == 0 {
			return deny(RuleWriteScopeDenied, fmt.Sprintf("opaque stdin execution via %q cannot be verified against allowed write scope", base)), true
		}
		if _, escapes := resolveTargetPathInState(pos[0], state); escapes {
			return deny(RuleWriteScopeDenied, fmt.Sprintf("shell script %q escapes workspace boundary", pos[0])), true
		}
	case interpreterCommands[base]:
		return checkInterpreterScope(base, args, state, allowedPaths)
	}
	return PolicyDecision{}, false
}

func checkInterpreterScope(base string, args []string, state shellDirState, allowedPaths []string) (PolicyDecision, bool) {
	inPlace, scripts, files := parseInterpreterArgs(base, args)
	if inPlace {
		if len(files) == 0 {
			return deny(RuleWriteScopeDenied, fmt.Sprintf("in-place %s command has no verifiable target files", base)), true
		}
		if dec, denied := checkScopedTargets(base, files, state, allowedPaths); denied {
			return dec, true
		}
	}
	for _, sc := range scripts {
		if mutating, targets, unresolved := analyzeInlineScript(base, sc); mutating {
			if dec, denied := checkScopedTargets(base, targets, state, allowedPaths); denied {
				return dec, true
			}
			if unresolved || len(targets) == 0 {
				return deny(RuleWriteScopeDenied, fmt.Sprintf("opaque mutating %s command cannot be verified against allowed write scope", base)), true
			}
		}
	}
	if len(scripts) == 0 && len(files) > 0 && base != "awk" && base != "gawk" && base != "mawk" {
		if files[0] == "-" {
			return deny(RuleWriteScopeDenied, fmt.Sprintf("opaque stdin execution via %q cannot be verified against allowed write scope", base)), true
		}
		if _, escapes := resolveTargetPathInState(files[0], state); escapes {
			return deny(RuleWriteScopeDenied, fmt.Sprintf("script %q escapes workspace boundary", files[0])), true
		}
	}
	return PolicyDecision{}, false
}

func parseInterpreterArgs(base string, args []string) (inPlace bool, scripts, files []string) {
	isAwk, isPy, hasFile := base == "awk" || base == "gawk" || base == "mawk", base == "python" || base == "python3", false
	valFlags := map[string]bool{"-m": true, "-W": true, "-X": true, "-r": true, "--require": true, "--import": true, "--loader": true, "-F": true, "-v": true, "-I": true, "-M": true, "-C": true}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return inPlace, scripts, append(files, args[i+1:]...)
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			files = append(files, a)
			continue
		}
		if isAwk && (a == "-i" || a == "-iinplace") {
			inPlace = inPlace || a == "-iinplace" || (i+1 < len(args) && args[i+1] == "inplace")
			if a == "-i" {
				i++
			}
			continue
		}
		if (base == "perl" || base == "ruby") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'i') {
			inPlace = true
		}
		evalNext := (isPy && a == "-c") || (base == "node" && (a == "-e" || a == "--eval" || a == "-p" || a == "--print")) ||
			(base == "php" && a == "-r") || (base == "perl" && (a == "-e" || a == "-E" || (!strings.HasPrefix(a, "--") && len(a) > 2 && strings.HasSuffix(a, "e")))) ||
			(!isPy && base != "node" && base != "php" && base != "perl" && a == "-e")
		if isPy && strings.HasPrefix(a, "-c") && len(a) > 2 {
			scripts = append(scripts, a[2:])
		} else if v, ok := strings.CutPrefix(a, "--eval="); base == "node" && ok {
			scripts = append(scripts, v)
		} else if v, ok := strings.CutPrefix(a, "--print="); base == "node" && ok {
			scripts = append(scripts, v)
		} else if evalNext && i+1 < len(args) {
			scripts, i = append(scripts, args[i+1]), i+1
		} else if a == "-f" || a == "--file" {
			hasFile, i = true, i+1
		} else if valFlags[a] {
			i++
		}
	}
	if isAwk && len(scripts) == 0 && !hasFile && len(files) > 0 {
		scripts, files = append(scripts, files[0]), files[1:]
	}
	return inPlace, scripts, files
}

func analyzeInlineScript(base, script string) (mutating bool, targets []string, unresolved bool) {
	isAwk := base == "awk" || base == "gawk" || base == "mawk"
	for i := 0; i < len(script); i++ {
		if script[i] == '\'' || script[i] == '"' || (!isAwk && script[i] == '`') {
			i, _ = scanQuotedEnd(script, i)
			continue
		}
		if isAwk && script[i] == '>' && (i+1 >= len(script) || script[i+1] != '=') {
			mutating = true
			if i+1 < len(script) && script[i+1] == '>' {
				i++
			}
			if rest := strings.TrimLeft(script[i+1:], " \t"); strings.HasPrefix(rest, `"`) {
				if end, ok := scanQuotedEnd(rest, 0); ok {
					targets, i = append(targets, rest[1:end]), len(script)-len(rest)+end
					continue
				}
			}
			unresolved = true
			continue
		}
		if script[i] != '(' {
			continue
		}
		qual, name := precedingCallName(script, i)
		if name == "" || (isAwk && name != "system") {
			continue
		}
		callArgs, endIdx, ok := parseCallArgs(script, i)
		if !ok {
			unresolved = true
			continue
		}
		m, t, u := classifyScriptCall(base, qual, name, callArgs, strings.TrimSpace(script[endIdx:]))
		mutating, unresolved, targets = mutating || m, unresolved || u, append(targets, t...)
	}
	return mutating, targets, unresolved
}

func classifyScriptCall(base, qual, name string, args []string, suffix string) (bool, []string, bool) {
	mode := scriptMutatorCalls[qual]
	if mode == 0 && strings.Count(qual, ".") >= 2 {
		parts := strings.Split(qual, ".")
		mode = scriptMutatorCalls[parts[len(parts)-2]+"."+name]
	}
	if mode == 0 {
		mode = scriptMutatorCalls[name]
	}
	switch mode {
	case 1:
		return true, nil, true
	case 2:
		return extractIndexedTargetArgs(args, 0)
	case 3:
		return extractIndexedTargetArgs(args, 0, 1)
	case 4:
		return extractIndexedTargetArgs(args, 1)
	}
	switch name {
	case "open", "fopen":
		return classifyOpenCall(base, args)
	case "Path":
		if strings.HasPrefix(suffix, ".read_") || strings.HasPrefix(suffix, ".exists") || strings.HasPrefix(suffix, ".is_") || strings.HasPrefix(suffix, ".stat") || strings.HasPrefix(suffix, ".name") || strings.HasPrefix(suffix, ".parent") || len(args) == 0 {
			return false, nil, false
		}
		parts := make([]string, len(args))
		for i, a := range args {
			val, ok := parseStringLiteral(a)
			if !ok {
				return false, nil, true
			}
			parts[i] = val
		}
		return false, []string{path.Join(parts...)}, false
	case "write", "writelines":
		return !strings.HasSuffix(qual, "stdout.write") && !strings.HasSuffix(qual, "stderr.write"), nil, false
	case "write_text", "write_bytes", "touch":
		return true, nil, false
	}
	return false, nil, false
}

func classifyOpenCall(base string, args []string) (bool, []string, bool) {
	if base == "perl" && len(args) >= 2 {
		val, ok := parseStringLiteral(args[1])
		if len(args) == 2 {
			if !ok {
				return true, nil, true
			}
			if strings.HasPrefix(val, ">") || strings.HasPrefix(val, "+>") {
				return true, []string{strings.TrimLeft(val, "+><")}, false
			}
			return false, nil, false
		}
		if !ok || strings.ContainsAny(val, ">+") {
			return extractIndexedTargetArgs(args, 2)
		}
		return false, nil, false
	}
	pathExpr, modeExpr, pos := "", "", 0
	for _, a := range args {
		if k, v, ok := strings.Cut(a, "="); ok && isPOSIXIdent(strings.TrimSpace(k)) {
			if k = strings.TrimSpace(k); k == "file" {
				pathExpr = strings.TrimSpace(v)
			} else if k == "mode" {
				modeExpr = strings.TrimSpace(v)
			}
		} else if pos++; pos == 1 {
			pathExpr = a
		} else if pos == 2 {
			modeExpr = a
		}
	}
	if modeExpr == "" {
		return false, nil, false
	}
	if mode, ok := parseStringLiteral(modeExpr); ok && !strings.ContainsAny(mode, "wax+>") {
		return false, nil, false
	}
	if val, ok := parseStringLiteral(pathExpr); ok {
		return true, []string{val}, false
	}
	return true, nil, true
}

func extractIndexedTargetArgs(args []string, indices ...int) (bool, []string, bool) {
	var targets []string
	unresolved := false
	for _, idx := range indices {
		if idx < len(args) {
			if val, ok := parseStringLiteral(args[idx]); ok {
				targets = append(targets, val)
				continue
			}
		}
		unresolved = true
	}
	return true, targets, unresolved
}

func scanQuotedEnd(s string, start int) (int, bool) {
	for i := start + 1; i < len(s); i++ {
		if s[i] == '\\' && s[start] != '`' && i+1 < len(s) {
			i++
		} else if s[i] == s[start] {
			return i, true
		}
	}
	return len(s) - 1, false
}

func precedingCallName(s string, parenIdx int) (qual, name string) {
	end := len(strings.TrimRight(s[:parenIdx], " \t"))
	start := end
	for start > 0 && (strings.ContainsRune("._", rune(s[start-1])) || (s[start-1] >= 'a' && s[start-1] <= 'z') || (s[start-1] >= 'A' && s[start-1] <= 'Z') || (s[start-1] >= '0' && s[start-1] <= '9')) {
		start--
	}
	qual = s[start:end]
	if idx := strings.LastIndexByte(qual, '.'); idx >= 0 {
		return qual, qual[idx+1:]
	}
	return qual, qual
}

func parseCallArgs(s string, openIdx int) ([]string, int, bool) {
	depth, start := 1, openIdx+1
	var args []string
	for i := openIdx + 1; i < len(s); i++ {
		if s[i] == '\'' || s[i] == '"' || s[i] == '`' {
			i, _ = scanQuotedEnd(s, i)
		} else if s[i] == '(' || s[i] == '[' || s[i] == '{' {
			depth++
		} else if s[i] == ')' || s[i] == ']' || s[i] == '}' {
			if depth--; depth == 0 {
				if arg := strings.TrimSpace(s[start:i]); arg != "" {
					args = append(args, arg)
				}
				return args, i + 1, true
			}
		} else if s[i] == ',' && depth == 1 {
			args, start = append(args, strings.TrimSpace(s[start:i])), i+1
		}
	}
	return nil, len(s), false
}

func parseStringLiteral(expr string) (string, bool) {
	s := strings.TrimSpace(expr)
	if len(s) >= 2 && strings.ContainsRune("rRbBuU", rune(s[0])) && (s[1] == '\'' || s[1] == '"') {
		s = s[1:]
	}
	if len(s) < 2 || (s[0] != '\'' && s[0] != '"' && s[0] != '`') {
		return "", false
	}
	if end, ok := scanQuotedEnd(s, 0); ok && end == len(s)-1 && (s[0] != '`' || !strings.Contains(s[1:end], "${")) {
		return s[1:end], true
	}
	return "", false
}

func resolveTargetPathInState(rawTarget string, state shellDirState) (string, bool) {
	norm := NormalizeTokenPath(rawTarget)
	if norm == "" || norm == "~" || strings.HasPrefix(norm, "~/") {
		return norm, norm != ""
	}
	if strings.HasPrefix(norm, "/") || (!state.unknown && state.boundRoot != "") {
		if state.boundRoot == "" {
			return norm, true
		}
		target := norm
		if !strings.HasPrefix(norm, "/") {
			target = filepath.Join(state.effectiveDir, filepath.FromSlash(norm))
		}
		if r, err := filepath.Rel(state.boundRoot, filepath.Clean(target)); err == nil && r != ".." && !strings.HasPrefix(r, "../") && !filepath.IsAbs(r) {
			return filepath.ToSlash(r), false
		}
		return filepath.Clean(target), true
	}
	if state.unknown {
		return norm, true
	}
	joined := path.Clean(path.Join(state.effectiveDir, norm))
	return joined, strings.HasPrefix(state.effectiveDir, "/") || joined == ".." || strings.HasPrefix(joined, "../")
}

func pathAllowedByScope(relPath string, allowedPaths []string) bool {
	normRel := strings.TrimSuffix(path.Clean(relPath), "/")
	for _, entry := range allowedPaths {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			isDir, cleaned := strings.HasSuffix(trimmed, "/"), path.Clean(strings.TrimSuffix(trimmed, "/"))
			if cleaned == "." || normRel == cleaned || (isDir && strings.HasPrefix(normRel, cleaned+"/")) {
				return true
			}
		}
	}
	return false
}

func checkFirstPerimeterPath(paths []string) (string, bool) {
	for _, p := range paths {
		if reason, blocked := CheckHarnessPerimeterPath(p); blocked {
			return reason, true
		}
	}
	return "", false
}

func extractPerimeterCandidates(arg string) []string {
	var out []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
			if t := strings.TrimLeft(s, "><@"); t != "" && t != s {
				out = append(out, t)
			}
		}
	}
	add(arg)
	for _, idx := range []int{strings.IndexByte(arg, '='), strings.LastIndexByte(arg, '=')} {
		if idx >= 0 && idx+1 < len(arg) {
			add(arg[idx+1:])
		}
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
		if r.Writes {
			if reason, blocked := checkFirstPerimeterPath([]string{r.Target, r.Raw}); blocked {
				return reason, true
			}
		}
	}
	if len(cmd.Args) <= 1 || isCtxAgentCommand(cmd.Args) || simpleReadOnlyCommands[path.Base(cmd.Args[0])] {
		return "", false
	}
	base := path.Base(cmd.Args[0])
	if base == "git" {
		return checkGitHarnessPerimeter(cmd.Args[1:])
	}
	if reason, blocked := checkFileCopyPerimeter(base, cmd.Args[1:]); blocked {
		return reason, true
	}
	if base == "sed" {
		if reason, blocked := checkSedHarnessPerimeter(cmd.Args[1:]); blocked {
			return reason, true
		}
	}
	for _, arg := range cmd.Args[1:] {
		if reason, blocked := checkFirstPerimeterPath(extractPerimeterCandidates(arg)); blocked {
			return reason, true
		}
		if interpreterCommands[base] || isShellBinary(base) {
			for _, frag := range splitInlineScriptTokens(arg) {
				if reason, blocked := checkFirstPerimeterPath(extractPerimeterCandidates(frag)); blocked {
					return reason, true
				}
			}
		}
	}
	return "", false
}

func checkSedHarnessPerimeter(args []string) (string, bool) {
	parsed := parseSedArgs(args)
	if reason, blocked := checkFirstPerimeterPath(append(append([]string(nil), parsed.positional...), parsed.scriptFiles...)); blocked {
		return reason, true
	}
	for _, sc := range parsed.scripts {
		info := inspectSedScript(sc)
		if reason, blocked := checkFirstPerimeterPath(append(append([]string(nil), info.writeTargets...), info.readTargets...)); blocked {
			return reason, true
		}
		for _, body := range info.execBodies {
			for _, frag := range splitInlineScriptTokens(body) {
				if reason, blocked := checkFirstPerimeterPath(extractPerimeterCandidates(frag)); blocked {
					return reason, true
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
	return checkFirstPerimeterPath([]string{dst, joinDestPath(src, dst)})
}

func checkFileCopyPerimeter(base string, args []string) (string, bool) {
	valueFlags := map[string]bool{"-S": true, "--suffix": true, "--backup": true}
	if base == "cp" || base == "install" {
		valueFlags["-m"], valueFlags["--mode"], valueFlags["-o"], valueFlags["--owner"], valueFlags["-g"], valueFlags["--group"] = true, true, true, true, true, true
	} else if base != "mv" && base != "ln" {
		return "", false
	}
	pos, dst := extractPositionalAndTargetDir(args, valueFlags)
	srcs := pos
	if dst == "" && len(pos) >= 2 {
		dst, srcs = pos[len(pos)-1], pos[:len(pos)-1]
	}
	if dst == "" {
		return "", false
	}
	if reason, blocked := CheckHarnessPerimeterPath(dst); blocked {
		return reason, true
	}
	for _, src := range srcs {
		if reason, blocked := checkJoinedDestinationPerimeter(src, dst); blocked {
			return reason, true
		}
	}
	return "", false
}
