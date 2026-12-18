package agentcli

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"vernier/internal/i18n"
)

var operatorOnlyCommands = map[string]bool{
	"setup": true, "init": true, "hook": true, "desk": true, "backup": true, "open": true, "status": true, "close": true,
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

func parseCatalogFullArgs(args []string, allowKey bool) (full bool, key string, err error) {
	positionalOnly := false
	for _, arg := range args {
		if !positionalOnly {
			if arg == "--" {
				positionalOnly = true
				continue
			}
			if arg == "-full" || arg == "--full" {
				full = true
				continue
			}
			if strings.HasPrefix(arg, "-full=") || strings.HasPrefix(arg, "--full=") {
				_, val, _ := strings.Cut(arg, "=")
				parsed, perr := strconv.ParseBool(val)
				if perr != nil {
					return false, "", fmt.Errorf("%s", usage)
				}
				full = parsed
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return false, "", fmt.Errorf("%s", usage)
			}
		}
		if !allowKey || key != "" {
			return false, "", fmt.Errorf("%s", usage)
		}
		if arg == "" {
			return false, "", fmt.Errorf("укажите имя документа")
		}
		key = arg
	}
	return full, key, nil
}

const vikingResourcePrefix = "viking://resources/"

func isVikingSearchArgs(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-overview" || arg == "--overview" || arg == "-read" || arg == "--read" ||
			strings.HasPrefix(arg, "-overview=") || strings.HasPrefix(arg, "--overview=") ||
			strings.HasPrefix(arg, "-read=") || strings.HasPrefix(arg, "--read=") {
			return true
		}
	}
	return false
}

func parseVikingSearchArgs(args []string) (mode, uri string, err error) {
	const needURI = "укажите URI ресурса viking://resources/..."
	set := func(nextMode, val string) error {
		if mode != "" {
			return errors.New("укажите ровно один режим чтения: -overview или -read")
		}
		if strings.TrimSpace(val) == "" {
			return errors.New(needURI)
		}
		mode, uri = nextMode, val
		return nil
	}
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			return "", "", fmt.Errorf("%s", usage)
		}
		name, val, hasEq := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(args[i], "--"), "-"), "=")
		if name != "overview" && name != "read" {
			return "", "", fmt.Errorf("%s", usage)
		}
		if !hasEq {
			if i+1 >= len(args) {
				return "", "", errors.New(needURI)
			}
			i++
			val = args[i]
		}
		if err := set(name, val); err != nil {
			return "", "", err
		}
	}
	if mode == "" || uri == "" {
		return "", "", errors.New(needURI)
	}
	return mode, uri, nil
}

func validateVikingResourceURI(uri, scope string) error {
	if err := checkVikingRawURI(uri); err != nil {
		return err
	}
	var normScope string
	if scope != "" {
		decodedScope, err := decodeVikingURI(scope, "")
		if err != nil {
			return err
		}
		normScope = strings.TrimRight(decodedScope, "/") + "/"
		if !strings.HasPrefix(uri, normScope) {
			return errors.New("некорректный URI ресурса viking://resources/: выход за пределы области scope")
		}
	}
	_, err := decodeVikingURI(uri, normScope)
	return err
}

func decodeVikingURI(uri, normScope string) (string, error) {
	if err := checkVikingRawURI(uri); err != nil {
		return "", err
	}
	cur := uri
	for range 2 {
		next, err := url.PathUnescape(cur)
		if err != nil {
			return "", errors.New("некорректный URI ресурса viking://resources/: некорректное percent-кодирование")
		}
		if next == cur {
			break
		}
		if err := checkVikingRawURI(next); err != nil {
			return "", err
		}
		if normScope != "" && !strings.HasPrefix(next, normScope) {
			return "", errors.New("некорректный URI ресурса viking://resources/: выход за пределы области scope")
		}
		cur = next
	}
	if strings.Contains(cur, "%") {
		if extra, err := url.PathUnescape(cur); err != nil || extra != cur {
			return "", errors.New("некорректный URI ресурса viking://resources/: избыточное percent-кодирование")
		}
	}
	return cur, nil
}

func checkVikingRawURI(uri string) error {
	if !strings.HasPrefix(uri, vikingResourcePrefix) {
		return errors.New("некорректный URI ресурса viking://resources/: требуется префикс viking://resources/")
	}
	for i := 0; i < len(uri); i++ {
		if uri[i] < 0x20 || uri[i] == 0x7f {
			return errors.New("некорректный URI ресурса viking://resources/: запрещённые управляющие символы")
		}
	}
	if strings.ContainsAny(uri, "?#\\") {
		return errors.New("некорректный URI ресурса viking://resources/: запрещённые символы в URI")
	}
	lower := strings.ToLower(uri)
	for _, forbidden := range []string{"%2e", "%2f", "%5c", "%00", "%0a", "%0d"} {
		if strings.Contains(lower, forbidden) {
			return errors.New("некорректный URI ресурса viking://resources/: запрещённая percent-последовательность")
		}
	}
	rest := strings.TrimPrefix(uri, vikingResourcePrefix)
	if rest == "" || strings.HasPrefix(rest, "/") || strings.Contains(rest, "//") {
		return errors.New("некорректный URI ресурса viking://resources/: пустой путь или двойной слэш")
	}
	trimmed := strings.TrimSuffix(rest, "/")
	if trimmed == "" {
		return errors.New("некорректный URI ресурса viking://resources/: отсутствует сегмент ресурса")
	}
	for _, part := range strings.Split(trimmed, "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("некорректный URI ресурса viking://resources/: обнаружен path traversal сегмент")
		}
	}
	return nil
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
	"proposal", "progress", "ask", "critical", "plan", "start", "stop", "submit",
	"inbox", "watch", "ack", "doctor", "worktree", "spec", "adr", "arch", "code",
	"context", "check", "check-write", "test-guard", "evaluate", "audit",
	"consult", "handoff", "wait", "merge-sync",
}

// SuggestCommand returns the closest candidate within Levenshtein distance <= 2, or "".
func SuggestCommand(input string, candidates []string) string {
	token := strings.ToLower(strings.TrimSpace(input))
	if token == "" {
		return ""
	}
	best := ""
	bestDist := 3
	for _, cand := range candidates {
		d := levenshteinDistance(token, strings.ToLower(cand))
		if d > 0 && d < bestDist {
			bestDist = d
			best = cand
		}
	}
	return best
}

func levenshteinDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev, curr := make([]int, len(rb)+1), make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}
