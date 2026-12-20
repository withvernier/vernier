package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/internal/i18n"
)

const ArtifactMaxTextBytes = 256 << 10

var (
	PartKey        = regexp.MustCompile("^R[1-9][0-9]?$")
	TaskKey        = regexp.MustCompile("^VRN-[1-9][0-9]*$")
	TaskPartKey    = regexp.MustCompile("^VRN-[1-9][0-9]*:R[1-9][0-9]?$")
	FullSHAPattern = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)
)

// UsageText holds the top-level CLI usage banner initialized by root agentcli.
var UsageText = "использование: vrn agent --help"

// PassthroughHelp looks up subcommand help text registered by root agentcli.
var PassthroughHelp func(cmd string) string

// WantsHelpFunc reports whether raw args request help before "--".
var WantsHelpFunc = func(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" || a == "help" {
			return true
		}
	}
	return false
}

func Flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

type MultiFlag []string

func (m *MultiFlag) String() string { return strconv.Itoa(len(*m)) }
func (m *MultiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func EncodeJSON(w io.Writer, v any, pretty bool) error {
	enc := json.NewEncoder(w)
	if pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(v)
}

func SplitFlagName(s string) (name string, hasEq bool) {
	if idx := strings.IndexByte(s, '='); idx >= 0 {
		return s[:idx], true
	}
	return s, false
}

func NormalizeLegacySubFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			out = append(out, a[1:])
		} else {
			out = append(out, a)
		}
	}
	return out
}

func ParseSinglePositiveID(name string, args []string, tailOut *int) (int64, error) {
	f := Flags(name)
	idFlag := f.Int64("id", 0, "")
	var tailFlag *int
	if tailOut != nil {
		tailFlag = f.Int("tail", 0, "")
	}
	var pos []string
	norm := NormalizeLegacySubFlags(args)
	for i := 0; i < len(norm); i++ {
		arg := norm[i]
		if arg == "-id" || (tailOut != nil && arg == "-tail") {
			if i+1 >= len(norm) {
				return 0, errors.New("missing flag value")
			}
			if err := f.Parse(norm[i : i+2]); err != nil {
				return 0, err
			}
			i++
			continue
		}
		if strings.HasPrefix(arg, "-id=") || (tailOut != nil && strings.HasPrefix(arg, "-tail=")) {
			if err := f.Parse([]string{arg}); err != nil {
				return 0, err
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return 0, fmt.Errorf("unknown flag %s", arg)
		}
		pos = append(pos, arg)
	}
	if tailOut != nil && tailFlag != nil {
		*tailOut = *tailFlag
	}
	if *idFlag > 0 && len(pos) == 0 {
		return *idFlag, nil
	}
	if *idFlag == 0 && len(pos) == 1 {
		id, err := strconv.ParseInt(strings.TrimSpace(pos[0]), 10, 64)
		if err == nil && id > 0 {
			return id, nil
		}
	}
	return 0, errors.New("invalid id")
}

func AppendUnique(dst []string, item string) []string {
	if item == "" || slices.Contains(dst, item) {
		return dst
	}
	return append(dst, item)
}

func Excerpt(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n]) + "..."
}

func TrimTailUTF8(raw string, maxBytes int) string {
	clean := strings.ReplaceAll(raw, "\x00", "")
	clean = strings.ToValidUTF8(clean, "")
	if len(clean) <= maxBytes {
		return clean
	}
	const prefix = "...[truncated head; tail preserved]...\n"
	keep := maxBytes - len(prefix)
	if keep <= 0 {
		return clean[len(clean)-maxBytes:]
	}
	tail := clean[len(clean)-keep:]
	for len(tail) > 0 && !utf8.ValidString(tail) {
		tail = tail[1:]
	}
	return prefix + tail
}

func ReadBodyFlag(body, evidencePath string, in io.Reader) (string, error) {
	if body == "-" && strings.TrimSpace(evidencePath) == "-" {
		return "", errors.New("нельзя читать -body и -evidence из stdin одновременно")
	}
	if body == "-" {
		data, err := io.ReadAll(io.LimitReader(in, 128<<10))
		if err != nil || len(data) >= 128<<10 {
			return "", errors.New("проверьте размер и формат ввода")
		}
		body = string(data)
	}
	return strings.TrimSpace(body), nil
}

func RunLocalGit(ctx context.Context, dir string, args ...string) (string, error) {
	gCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(gCtx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func GitResolveTopLevel(ctx context.Context, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--show-toplevel")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	raw, err := cmd.Output()
	if err != nil {
		return "", errors.New("репозиторий Git не найден")
	}
	root := strings.TrimSpace(string(raw))
	if physical, err := filepath.EvalSymlinks(root); err == nil {
		root = physical
	}
	return root, nil
}

func GitResolveCommit(ctx context.Context, root, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--verify", ref+"^{commit}")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	raw, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("коммит %q не найден в репозитории", ref)
	}
	return strings.TrimSpace(string(raw)), nil
}

// ResolveCLILocale determines the active CLI locale from an explicit flag value or VRN_LANG.
func ResolveCLILocale(explicit string) i18n.Locale {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return i18n.NormalizeLocale(trimmed)
	}
	if envLang := strings.TrimSpace(os.Getenv("VRN_LANG")); envLang != "" {
		return i18n.NormalizeLocale(envLang)
	}
	return i18n.LocaleRU
}

// ExtractLangFlag scans leading CLI flags (before the first command token or "--")
// and returns the value of -lang / --lang if present.
func ExtractLangFlag(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return ""
		}
		if arg == "-lang" || arg == "--lang" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if val, ok := strings.CutPrefix(arg, "-lang="); ok {
			return val
		}
		if val, ok := strings.CutPrefix(arg, "--lang="); ok {
			return val
		}
		if arg == "-port" || arg == "--port" {
			i++
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			return ""
		}
	}
	return ""
}

// LocalizeUsageHeader replaces the default Russian "Использование:" header in help text
// with the localized usage label for loc.
func LocalizeUsageHeader(loc i18n.Locale, text string) string {
	if loc == i18n.LocaleRU {
		return text
	}
	const ruHeader = "Использование:"
	if strings.HasPrefix(text, ruHeader) {
		return i18n.T(loc, "cli.usage.label") + ":" + strings.TrimPrefix(text, ruHeader)
	}
	return text
}
