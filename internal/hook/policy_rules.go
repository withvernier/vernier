package hook

import (
	"fmt"
	"path"
	"strings"
)

var (
	chiefReadOnlyVrnSubs = map[string]bool{
		"brief": true, "show": true, "context": true, "next": true, "doctor": true, "audit": true,
		"intake": true, "fleet": true, "inbox": true, "watch": true, "wait": true, "help": true,
		"search": true, "thread": true, "review": true, "test-guard": true, "code": true, "metrics": true, "research": true,
		"-h": true, "--help": true,
	}
	chiefReadOnlySpecSubs = map[string]bool{
		"list": true, "show": true, "validate": true, "abstract": true, "overview": true,
		"read": true, "ls": true, "tree": true, "relations": true, "browse": true,
	}
)

func isChiefReadOnlyCommand(cmd ShellCommand) (bool, string) {
	if ok, reason := isReadOnlyCommand(cmd); !ok {
		return false, reason
	}
	if isCtxAgentCommand(cmd.Args) {
		return isChiefReadOnlyVrnAgent(cmd.Args)
	}
	return true, ""
}

func isChiefReadOnlyVrnAgent(args []string) (bool, string) {
	if len(args) == 0 {
		return false, "empty vrn agent command"
	}
	base := path.Base(path.Clean(strings.ReplaceAll(args[0], "\\", "/")))
	rest := skipCtxPortFlags(args[1:])
	if base == "vrn" && len(rest) > 0 && rest[0] == "agent" {
		rest = skipCtxPortFlags(rest[1:])
	}
	if len(rest) == 0 {
		return false, "vrn agent missing read-only subcommand"
	}
	sub := strings.ToLower(strings.TrimSpace(rest[0]))
	if chiefReadOnlyVrnSubs[sub] {
		return true, ""
	}
	sub2 := ""
	if len(rest) > 1 {
		sub2 = strings.ToLower(strings.TrimSpace(rest[1]))
	}
	if (sub == "spec" && chiefReadOnlySpecSubs[sub2]) ||
		(sub == "adr" && (sub2 == "list" || sub2 == "show")) ||
		(sub == "arch" && (sub2 == "trace" || sub2 == "check")) ||
		(sub == "journal" && (sub2 == "list" || sub2 == "show" || sub2 == "search" || sub2 == "-h" || sub2 == "--help")) ||
		(sub == "friction" && (sub2 == "list" || sub2 == "-h" || sub2 == "--help")) ||
		(sub == "worktree" && sub2 == "audit") {
		return true, ""
	}
	return false, fmt.Sprintf("vrn agent subcommand %q is not in chief read-only allowlist", strings.TrimSpace(strings.Join(rest[:min(2, len(rest))], " ")))
}

func isReadOnlyCommand(cmd ShellCommand) (bool, string) {
	for _, r := range cmd.Redirections {
		if r.Writes {
			return false, fmt.Sprintf("output redirection %s %s is not read-only", r.Op, r.Target)
		}
	}

	for _, assign := range cmd.EnvAssigns {
		key, _, ok := strings.Cut(assign, "=")
		if !ok {
			continue
		}
		if dangerousEnvVars[key] || strings.HasPrefix(key, "BASH_FUNC_") {
			return false, fmt.Sprintf("environment override %s is not allowed in read-only phase", key)
		}
	}

	if len(cmd.Args) == 0 {
		return false, "bare assignment or redirection is not allowed in read-only phase"
	}

	prog := cmd.Args[0]
	base := path.Base(prog)

	// vrn-agent and `vrn agent ...` are explicitly allowed in spec/review.
	if isCtxAgentCommand(cmd.Args) {
		return true, ""
	}

	// Only bare command names or standard system paths are allowed for read-only tools.
	if strings.Contains(prog, "/") && !isStandardBinPath(prog) {
		return false, fmt.Sprintf("non-standard executable path %q is not in read-only allowlist", prog)
	}

	if base == "tree" {
		return isReadOnlyTree(cmd.Args[1:])
	}
	if simpleReadOnlyCommands[base] {
		return true, ""
	}

	switch base {
	case "git":
		return isReadOnlyGit(cmd.Args[1:])
	case "go":
		return isReadOnlyGo(cmd.Args[1:])
	case "rg":
		return isReadOnlyRipgrep(cmd.Args[1:])
	case "sort":
		return isReadOnlySort(cmd.Args[1:])
	case "uniq":
		return isReadOnlyUniq(cmd.Args[1:])
	case "find":
		return isReadOnlyFind(cmd.Args[1:])
	case "fd":
		return isReadOnlyFd(cmd.Args[1:])
	case "sed":
		return isReadOnlySed(cmd.Args[1:])
	default:
		if handled, ok, reason := isExtraReadOnlyCommand(base, cmd.Args[1:]); handled {
			return ok, reason
		}
		return false, fmt.Sprintf("command %q is not in read-only allowlist", base)
	}
}

func isReadOnlyGo(args []string) (bool, string) {
	if len(args) == 0 {
		return false, "go missing subcommand"
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "test", "vet", "list", "doc", "env", "version":
	default:
		return false, fmt.Sprintf("go subcommand %q is not in read-only allowlist", sub)
	}
	for _, a := range rest {
		if a == "--" {
			break
		}
		flagName, _, _ := strings.Cut(a, "=")
		trimmed := strings.TrimPrefix(strings.TrimPrefix(flagName, "--"), "-")
		if trimmed == "toolexec" {
			return false, fmt.Sprintf("go %s flag %q executes arbitrary binary", sub, a)
		}
		switch sub {
		case "test":
			switch strings.TrimPrefix(trimmed, "test.") {
			case "exec", "o", "c", "cpuprofile", "memprofile", "blockprofile", "mutexprofile", "trace", "coverprofile", "outputdir":
				return false, fmt.Sprintf("go test flag %q writes files or executes arbitrary binary", a)
			}
		case "vet":
			if trimmed == "vettool" {
				return false, "go vet -vettool executes arbitrary binary"
			}
		case "env":
			if trimmed == "w" || trimmed == "u" {
				return false, fmt.Sprintf("go env flag %q mutates environment config", a)
			}
		}
	}
	return true, ""
}

func isReadOnlyRipgrep(args []string) (bool, string) {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--pre" || strings.HasPrefix(a, "--pre=") {
			return false, "rg --pre executes external preprocessor"
		}
	}
	return true, ""
}
func isReadOnlySort(args []string) (bool, string) {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-o" || a == "--output" || strings.HasPrefix(a, "--output=") || (strings.HasPrefix(a, "-o") && len(a) > 2) {
			return false, "sort -o/--output writes to a file"
		}
		if a == "--compress-program" || strings.HasPrefix(a, "--compress-program=") {
			return false, "sort --compress-program executes external command"
		}
	}
	return true, ""
}
func isReadOnlyUniq(args []string) (bool, string) {
	positional := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional += len(args) - i - 1
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			if a == "-f" || a == "-s" || a == "-w" || a == "--skip-fields" || a == "--skip-chars" || a == "--check-chars" {
				i++
			}
			continue
		}
		positional++
	}
	if positional > 1 {
		return false, "uniq with output file argument is not read-only"
	}
	return true, ""
}
func isReadOnlyFind(args []string) (bool, string) {
	for _, a := range args {
		if findMutatingFlags[a] {
			return false, fmt.Sprintf("find flag %q is not read-only", a)
		}
	}
	return true, ""
}
func isReadOnlyTree(args []string) (bool, string) {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-o" || (strings.HasPrefix(a, "-o") && len(a) > 2 && !strings.HasPrefix(a, "--")) {
			return false, "tree -o writes output to a file"
		}
	}
	return true, ""
}
func isReadOnlyFd(args []string) (bool, string) {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "-x" || a == "-X" || a == "--exec" || a == "--exec-batch" ||
			strings.HasPrefix(a, "--exec=") || strings.HasPrefix(a, "--exec-batch=") ||
			(strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsAny(a[1:], "xX")) {
			return false, fmt.Sprintf("fd flag %q executes external commands", a)
		}
	}
	return true, ""
}

func isReadOnlySed(args []string) (bool, string) {
	var scripts []string
	hasExplicitScript := false
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		if strings.HasPrefix(a, "--") {
			switch {
			case a == "--in-place" || strings.HasPrefix(a, "--in-place="):
				return false, "sed --in-place mutates files"
			case a == "--file" || strings.HasPrefix(a, "--file="):
				return false, "sed --file cannot be verified as read-only"
			case a == "--expression":
				if i+1 >= len(args) {
					return false, "sed --expression missing script"
				}
				scripts = append(scripts, args[i+1])
				hasExplicitScript = true
				i += 2
			case strings.HasPrefix(a, "--expression="):
				scripts = append(scripts, strings.TrimPrefix(a, "--expression="))
				hasExplicitScript = true
				i++
			case a == "--quiet" || a == "--silent" || a == "--regexp-extended" ||
				a == "--posix" || a == "--unbuffered" || a == "--null-data":
				i++
			default:
				return false, fmt.Sprintf("unsupported sed flag %q", a)
			}
			continue
		}

		// Short flags (may be clustered, e.g. -ni, -nE, -i.bak).
		flags := a[1:]
		for j := 0; j < len(flags); j++ {
			f := flags[j]
			switch f {
			case 'i':
				return false, "sed -i mutates files in-place"
			case 'f':
				return false, "sed -f cannot be verified as read-only"
			case 'e':
				if j+1 < len(flags) {
					scripts = append(scripts, flags[j+1:])
				} else {
					if i+1 >= len(args) {
						return false, "sed -e missing script"
					}
					i++
					scripts = append(scripts, args[i])
				}
				hasExplicitScript = true
				j = len(flags)
			case 'n', 'E', 'r', 'u', 'z', 'l':
				continue
			default:
				return false, fmt.Sprintf("unsupported sed flag -%c", f)
			}
		}
		i++
	}

	if !hasExplicitScript {
		if i >= len(args) {
			return false, "sed missing script"
		}
		scripts = append(scripts, args[i])
	}

	for _, sc := range scripts {
		if !sedScriptIsReadOnly(sc) {
			return false, fmt.Sprintf("sed script %q contains write or execute command", sc)
		}
	}
	return true, ""
}

type sedParsedArgs struct {
	scripts, scriptFiles, positional []string
	inPlace, hasFileFlag             bool
}

func parseSedArgs(args []string) sedParsedArgs {
	var parsed sedParsedArgs
	hasScriptFlag := false

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			parsed.positional = append(parsed.positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			parsed.positional = append(parsed.positional, args[i:]...)
			break
		}
		if strings.HasPrefix(a, "--") {
			switch {
			case a == "--in-place" || strings.HasPrefix(a, "--in-place="):
				parsed.inPlace = true
			case a == "--expression":
				hasScriptFlag = true
				if i+1 < len(args) {
					parsed.scripts = append(parsed.scripts, args[i+1])
					i++
				}
			case strings.HasPrefix(a, "--expression="):
				hasScriptFlag = true
				parsed.scripts = append(parsed.scripts, strings.TrimPrefix(a, "--expression="))
			case a == "--file":
				hasScriptFlag = true
				parsed.hasFileFlag = true
				if i+1 < len(args) {
					parsed.scriptFiles = append(parsed.scriptFiles, args[i+1])
					i++
				}
			case strings.HasPrefix(a, "--file="):
				hasScriptFlag = true
				parsed.hasFileFlag = true
				parsed.scriptFiles = append(parsed.scriptFiles, strings.TrimPrefix(a, "--file="))
			}
			continue
		}

		flags := a[1:]
		for j := 0; j < len(flags); j++ {
			switch flags[j] {
			case 'i':
				parsed.inPlace = true
				if j+1 < len(flags) {
					j = len(flags)
				} else if i+1 < len(args) {
					next := args[i+1]
					if next == "" {
						i++
					} else if strings.HasPrefix(next, ".") && i+3 < len(args) {
						i++
					}
				}
			case 'e':
				hasScriptFlag = true
				if j+1 < len(flags) {
					parsed.scripts = append(parsed.scripts, flags[j+1:])
				} else if i+1 < len(args) {
					i++
					parsed.scripts = append(parsed.scripts, args[i])
				}
				j = len(flags)
			case 'f':
				hasScriptFlag = true
				parsed.hasFileFlag = true
				if j+1 < len(flags) {
					parsed.scriptFiles = append(parsed.scriptFiles, flags[j+1:])
				} else if i+1 < len(args) {
					i++
					parsed.scriptFiles = append(parsed.scriptFiles, args[i])
				}
				j = len(flags)
			}
		}
	}

	if !hasScriptFlag && len(parsed.positional) > 0 {
		parsed.scripts = append(parsed.scripts, parsed.positional[0])
		parsed.positional = parsed.positional[1:]
	}
	return parsed
}

type sedScriptInfo struct {
	readTargets, writeTargets, execBodies []string
	hasWrite, hasExec, hasRead, malformed bool
}

func appendSedPathTarget(dst []string, raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return dst
	}
	dst = append(dst, trimmed)
	if before, _, ok := strings.Cut(trimmed, ";"); ok {
		if b := strings.TrimSpace(before); b != "" {
			dst = append(dst, b)
		}
	}
	if before := strings.TrimSpace(strings.TrimRight(trimmed, "}")); before != "" && before != trimmed {
		dst = append(dst, before)
	}
	return dst
}

func inspectSedScript(script string) sedScriptInfo {
	var info sedScriptInfo
	i := 0
	for i < len(script) {
		for i < len(script) && (script[i] == ' ' || script[i] == '\t' || script[i] == '\n' || script[i] == ';') {
			i++
		}
		if i >= len(script) {
			break
		}
		i = skipSedAddress(script, i)
		if i >= len(script) {
			break
		}
		for i < len(script) && (script[i] == ' ' || script[i] == '\t' || script[i] == '!' || script[i] == '{' || script[i] == '}') {
			i++
		}
		if i >= len(script) {
			break
		}

		cmd := script[i]
		i++
		switch cmd {
		case 'w', 'W':
			info.hasWrite = true
			start := i
			for i < len(script) && script[i] != '\n' {
				i++
			}
			info.writeTargets = appendSedPathTarget(info.writeTargets, script[start:i])
		case 'r', 'R':
			info.hasRead = true
			start := i
			for i < len(script) && script[i] != '\n' {
				i++
			}
			info.readTargets = appendSedPathTarget(info.readTargets, script[start:i])
		case 'e':
			info.hasExec = true
			start := i
			for i < len(script) && script[i] != '\n' {
				i++
			}
			if body := strings.TrimSpace(script[start:i]); body != "" {
				info.execBodies = append(info.execBodies, body)
			}
		case 's', 'y':
			if i >= len(script) {
				info.malformed = true
				return info
			}
			delim := script[i]
			i++
			var closed bool
			i, closed = skipSedDelimited(script, i, delim)
			if !closed {
				info.malformed = true
				return info
			}
			i, closed = skipSedDelimited(script, i, delim)
			if !closed {
				info.malformed = true
				return info
			}
			for i < len(script) && script[i] != ';' && script[i] != '\n' && script[i] != '}' {
				fl := script[i]
				i++
				if fl == 'e' {
					info.hasExec = true
				} else if fl == 'w' || fl == 'W' {
					info.hasWrite = true
					start := i
					for i < len(script) && script[i] != '\n' {
						i++
					}
					info.writeTargets = appendSedPathTarget(info.writeTargets, script[start:i])
					break
				}
			}
		case '#':
			for i < len(script) && script[i] != '\n' {
				i++
			}
		case 'a', 'c', 'i', 'b', 't', 'T', ':':
			for i < len(script) && script[i] != '\n' && script[i] != ';' {
				i++
			}
		default:
			// Single-char commands (p, d, D, n, N, q, Q, g, G, h, H, x, l, =, P, etc.)
		}
	}
	return info
}

func sedScriptIsReadOnly(script string) bool {
	info := inspectSedScript(script)
	return !info.hasWrite && !info.hasExec && !info.hasRead && !info.malformed
}
func skipSedAddress(s string, i int) int {
	for range 2 {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			return i
		}
		switch {
		case s[i] >= '0' && s[i] <= '9':
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				i++
			}
		case s[i] == '$':
			i++
		case s[i] == '/':
			i, _ = skipSedDelimited(s, i+1, '/')
		case s[i] == '\\' && i+1 < len(s):
			i, _ = skipSedDelimited(s, i+2, s[i+1])
		default:
			return i
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && s[i] == ',' {
			i++
			continue
		}
		break
	}
	return i
}
func skipSedDelimited(s string, i int, delim byte) (int, bool) {
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if s[i] == delim {
			return i + 1, true
		}
		i++
	}
	return i, false
}
