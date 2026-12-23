package agentcli

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/i18n"
	"vernier/internal/openspec"
)

var operatorOnlyCommands = map[string]bool{
	"setup": true, "init": true, "hook": true, "desk": true, "demo": true, "backup": true, "open": true, "status": true, "close": true, "pair": true, "login": true, "logout": true,
}

var globalValueFlags = map[string]bool{
	"port":           true,
	"lang":           true,
	"server":         true,
	"project":        true,
	"remote-project": true,
	"token":          true,
	"ca-cert":        true,
	"profile":        true,
	"remote-profile": true,
}

func matchGlobalValueFlag(arg string) (takesNext bool, matched bool) {
	if !strings.HasPrefix(arg, "-") {
		return false, false
	}
	trimmed := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
	name, _, hasEq := strings.Cut(trimmed, "=")
	if !globalValueFlags[name] {
		return false, false
	}
	return !hasEq, true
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
		case arg == "-pretty" || arg == "--pretty":
			pretty = true
		case strings.HasPrefix(arg, "-pretty=") || strings.HasPrefix(arg, "--pretty="):
			_, val, _ := strings.Cut(arg, "=")
			pretty, _ = strconv.ParseBool(val)
		case strings.HasPrefix(arg, "-"):
			if takesNext, matched := matchGlobalValueFlag(arg); matched && takesNext {
				i++
			}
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

func localizeUsageBanner(loc i18n.Locale, text string) string {
	label := i18n.T(loc, "cli.usage.label")
	if label == "" {
		return text
	}
	for _, prefix := range []string{"Usage:", "Использование:"} {
		if strings.HasPrefix(text, prefix) {
			return label + ":" + strings.TrimPrefix(text, prefix)
		}
	}
	return text
}

func printPassthroughHelpLocalized(out io.Writer, cmd string, loc i18n.Locale) error {
	var (
		text string
		ok   bool
	)
	if loc == i18n.LocaleRU {
		text, ok = passthroughCommandHelp[cmd]
	} else {
		text, ok = passthroughCommandHelpEN[cmd]
		if !ok {
			text, ok = passthroughCommandHelp[cmd]
		}
	}
	if !ok {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	_, err := fmt.Fprintln(out, localizeUsageBanner(loc, text))
	return err
}

func subcommandUsageErrorLocalized(loc i18n.Locale, subcmd, reason string) error {
	cleanReason := strings.Join(strings.Fields(reason), " ")
	if cleanReason == "" {
		cleanReason = i18n.T(loc, "cli.error.invalid_command_params")
	}
	syntax, ok := deskclient.SubcommandUsage[subcmd]
	if !ok {
		if subcmd != "" {
			syntax = "vrn agent " + subcmd + " --help"
		} else {
			syntax = "vrn agent --help"
		}
	}
	suffix := "\n" + i18n.T(loc, "cli.usage.label") + ": " + syntax
	if len(cleanReason)+len(suffix) > maxUsageErrorBytes {
		cleanReason = truncateUsageUTF8Bytes(cleanReason, maxUsageErrorBytes-len(suffix))
	}
	return errors.New(cleanReason + suffix)
}

func relocalizeUsageErrorLabel(err error, loc i18n.Locale) error {
	if err == nil {
		return nil
	}
	if _, _, ok := IsHookExit(err); ok {
		return err
	}
	envLoc := ResolveCLILocale("")
	if loc == envLoc {
		return err
	}
	envLabel := i18n.T(envLoc, "cli.usage.label")
	locLabel := i18n.T(loc, "cli.usage.label")
	if envLabel == "" || locLabel == "" || envLabel == locLabel {
		return err
	}
	msg := err.Error()
	oldPrefix := "\n" + envLabel + ": "
	idx := strings.LastIndex(msg, oldPrefix)
	if idx < 0 {
		return err
	}
	reason := msg[:idx]
	suffix := "\n" + locLabel + ": " + msg[idx+len(oldPrefix):]
	if len(reason)+len(suffix) > maxUsageErrorBytes {
		reason = truncateUsageUTF8Bytes(reason, maxUsageErrorBytes-len(suffix))
	}
	return errors.New(reason + suffix)
}

func truncateUsageUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		return strings.Repeat(".", max(maxBytes, 0))
	}
	limit := maxBytes - 3
	cut := 0
	for i := range s {
		if i > limit {
			break
		}
		cut = i
	}
	if cut == 0 {
		return "..."
	}
	return strings.TrimRight(s[:cut], " ") + "..."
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
		if d == 0 {
			return ""
		}
		if d < bestDist {
			bestDist = d
			best = cand
		}
	}
	return best
}
