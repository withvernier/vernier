package agentcli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"vernier/internal/i18n"
	"vernier/internal/openspec"
)

var operatorOnlyCommands = map[string]bool{
	"setup": true, "init": true, "hook": true, "desk": true, "demo": true, "backup": true, "open": true, "status": true, "close": true, "pair": true,
}

func firstCommandToken(args []string) string { cmd, _ := splitCommandAndArgs(args); return cmd }

func splitCommandAndArgs(args []string) (string, []string) {
	cmd, rest, _ := splitCommandFlagsAndArgs(args)
	return cmd, rest
}

func splitCommandFlagsAndArgs(args []string) (cmd string, rest []string, pretty bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return "", nil, pretty
		case arg == "-port" || arg == "--port":
			i++
		case strings.HasPrefix(arg, "-port=") || strings.HasPrefix(arg, "--port="):
		case arg == "-lang" || arg == "--lang":
			i++
		case strings.HasPrefix(arg, "-lang=") || strings.HasPrefix(arg, "--lang="):
		case arg == "-pretty" || arg == "--pretty":
			pretty = true
		case strings.HasPrefix(arg, "-pretty=") || strings.HasPrefix(arg, "--pretty="):
			_, val, _ := strings.Cut(arg, "=")
			pretty, _ = strconv.ParseBool(val)
		case strings.HasPrefix(arg, "-"):
		default:
			return arg, args[i+1:], pretty
		}
	}
	return "", nil, pretty
}

// wantsHelp reports whether args requests help (-h or --help) before a "--" terminator.
func wantsHelp(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-h" || arg == "--help" {
			return true
		}
	}
	return false
}

// WantsHelp reports whether args requests help (-h or --help) before "--".
func WantsHelp(args []string) bool {
	return wantsHelp(args)
}

func printPassthroughHelpLocalized(out io.Writer, cmd string, loc i18n.Locale) error {
	text, ok := passthroughCommandHelp[cmd]
	if !ok {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	_, err := fmt.Fprintln(out, LocalizeUsageHeader(loc, text))
	return err
}

var publicAgentCommands = []string{
	"brief", "show", "next", "thread", "review", "search",
	"proposal", "discover", "progress", "ask", "critical", "plan", "start", "stop", "submit",
	"metrics", "inbox", "watch", "ack", "doctor", "worktree", "spec", "adr", "arch", "code",
	"context", "check", "check-write", "test-guard", "evaluate", "artifact", "discovery", "audit",
	"consult", "handoff", "wait", "wave", "journal", "rag", "research",
	"friction", "merge-checks", "merge-sync", "intake", "fleet",
}

// SuggestCommand returns the closest candidate within Levenshtein distance <= 2, or "".
func SuggestCommand(input string, candidates []string) string {
	token := []rune(strings.ToLower(strings.TrimSpace(input)))
	if len(token) == 0 {
		return ""
	}
	best := ""
	bestDist := 3
	for _, cand := range candidates {
		d := openspec.LevenshteinDistance(token, []rune(strings.ToLower(cand)))
		if d > 0 && d < bestDist {
			bestDist = d
			best = cand
		}
	}
	return best
}
