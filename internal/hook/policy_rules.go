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
	if sub == "plugin" {
		return isChiefReadOnlyPluginArgs(rest[1:])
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

func isChiefReadOnlyPluginArgs(rest []string) (bool, string) {
	if len(rest) == 0 {
		return false, `vrn agent subcommand "plugin" is not in chief read-only allowlist`
	}
	sub := strings.ToLower(strings.TrimSpace(rest[0]))
	switch sub {
	case "list", "tools", "sources", "fetch", "-h", "--help":
		return true, ""
	case "call":
		for _, arg := range rest[1:] {
			if arg == "--" {
				break
			}
			flagName, _, _ := strings.Cut(arg, "=")
			trimmed := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(flagName, "--"), "-"))
			if trimmed == "approval-digest" || trimmed == "bound-approval-digest" {
				return false, fmt.Sprintf("vrn agent plugin call flag %q is not allowed in chief read-only mode", arg)
			}
		}
		return true, ""
	default:
		return false, fmt.Sprintf("vrn agent subcommand %q is not in chief read-only allowlist", "plugin "+sub)
	}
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
