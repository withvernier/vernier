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
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alecthomas/kong"

	"vernier/internal/i18n"
)

const ArtifactMaxTextBytes = 256 << 10

var (
	PartKey        = regexp.MustCompile("^R[1-9][0-9]?$")
	TaskKey        = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$`)
	TaskPartKey    = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*:R[1-9][0-9]?$`)
	FullSHAPattern = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)
)

// UsageText holds the top-level CLI usage banner initialized by root agentcli.
var UsageText = "использование: vrn agent --help"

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

type flagSpec struct {
	name, usage, defValue string
	isBool                bool
	set                   func(string) error
}

// FlagSet parses command-line flags using github.com/alecthomas/kong while preserving
// compatibility with legacy single-dash/double-dash flag declarations and Visit callbacks.
type FlagSet struct {
	name    string
	specs   []*flagSpec
	byName  map[string]*flagSpec
	visited map[string]bool
	args    []string
}

func Flags(name string) *FlagSet {
	return &FlagSet{name: name, byName: map[string]*flagSpec{}, visited: map[string]bool{}}
}

func (f *FlagSet) addSpec(spec *flagSpec) {
	if _, exists := f.byName[spec.name]; exists {
		if idx := slices.IndexFunc(f.specs, func(s *flagSpec) bool { return s.name == spec.name }); idx >= 0 {
			f.specs[idx] = spec
		}
	} else {
		f.specs = append(f.specs, spec)
	}
	f.byName[spec.name] = spec
}

func (f *FlagSet) BoolVar(p *bool, name string, value bool, usage string) {
	*p = value
	f.addSpec(&flagSpec{name: name, usage: usage, defValue: strconv.FormatBool(value), isBool: true, set: func(raw string) error {
		v, err := strconv.ParseBool(raw)
		if err == nil {
			*p = v
		}
		return err
	}})
}

func (f *FlagSet) Bool(name string, value bool, usage string) *bool {
	p := new(bool)
	f.BoolVar(p, name, value, usage)
	return p
}

func (f *FlagSet) IntVar(p *int, name string, value int, usage string) {
	*p = value
	f.addSpec(&flagSpec{name: name, usage: usage, defValue: strconv.Itoa(value), set: func(raw string) error {
		v, err := strconv.ParseInt(raw, 0, strconv.IntSize)
		if err == nil {
			*p = int(v)
		}
		return err
	}})
}

func (f *FlagSet) Int(name string, value int, usage string) *int {
	p := new(int)
	f.IntVar(p, name, value, usage)
	return p
}

func (f *FlagSet) Int64Var(p *int64, name string, value int64, usage string) {
	*p = value
	f.addSpec(&flagSpec{name: name, usage: usage, defValue: strconv.FormatInt(value, 10), set: func(raw string) error {
		v, err := strconv.ParseInt(raw, 0, 64)
		if err == nil {
			*p = v
		}
		return err
	}})
}

func (f *FlagSet) Int64(name string, value int64, usage string) *int64 {
	p := new(int64)
	f.Int64Var(p, name, value, usage)
	return p
}

func (f *FlagSet) StringVar(p *string, name string, value string, usage string) {
	*p = value
	f.addSpec(&flagSpec{name: name, usage: usage, defValue: value, set: func(raw string) error {
		*p = raw
		return nil
	}})
}

func (f *FlagSet) String(name string, value string, usage string) *string {
	p := new(string)
	f.StringVar(p, name, value, usage)
	return p
}

func (f *FlagSet) DurationVar(p *time.Duration, name string, value time.Duration, usage string) {
	*p = value
	f.addSpec(&flagSpec{name: name, usage: usage, defValue: value.String(), set: func(raw string) error {
		v, err := time.ParseDuration(raw)
		if err == nil {
			*p = v
		}
		return err
	}})
}

func (f *FlagSet) Duration(name string, value time.Duration, usage string) *time.Duration {
	p := new(time.Duration)
	f.DurationVar(p, name, value, usage)
	return p
}

func (f *FlagSet) Var(value flag.Value, name string, usage string) {
	bf, ok := value.(interface{ IsBoolFlag() bool })
	f.addSpec(&flagSpec{name: name, usage: usage, defValue: value.String(), isBool: ok && bf.IsBoolFlag(), set: value.Set})
}

func (f *FlagSet) Func(name string, usage string, fn func(string) error) {
	f.addSpec(&flagSpec{name: name, usage: usage, set: fn})
}

func (f *FlagSet) Parse(args []string) error {
	f.visited = map[string]bool{}
	f.args = nil

	fields := make([]reflect.StructField, 0, len(f.specs)+1)
	opts := make([]kong.Option, 0, len(f.specs)+5)
	opts = append(opts, kong.Name(f.name), kong.Writers(io.Discard, io.Discard), kong.NoDefaultHelp(), kong.WithHyphenPrefixedParameters(true), kong.Exit(func(int) {}))
	for i, spec := range f.specs {
		typeName := "f" + strconv.Itoa(i)
		fields = append(fields, reflect.StructField{
			Name: "F" + strconv.Itoa(i),
			Type: reflect.TypeOf(struct{}{}),
			Tag:  reflect.StructTag(fmt.Sprintf(`name:%q type:%q`, spec.name, typeName)),
		})
		s := spec
		apply := func(raw string) error {
			if err := s.set(raw); err != nil {
				return err
			}
			f.visited[s.name] = true
			return nil
		}
		if s.isBool {
			opts = append(opts, kong.NamedMapper(typeName, kongBoolFlagMapper{set: apply}))
		} else {
			opts = append(opts, kong.NamedMapper(typeName, kongValueFlagMapper{name: s.name, set: apply}))
		}
	}
	fields = append(fields, reflect.StructField{Name: "Args", Type: reflect.TypeOf([]string(nil)), Tag: `arg:"" optional:""`})

	targetVal := reflect.New(reflect.StructOf(fields))
	parser, err := kong.New(targetVal.Interface(), opts...)
	if err != nil {
		return err
	}
	if _, err := parser.Parse(f.normalizeArgs(args)); err != nil {
		return err
	}
	if parsedArgs, ok := targetVal.Elem().Field(len(f.specs)).Interface().([]string); ok {
		f.args = parsedArgs
	}
	return nil
}

func (f *FlagSet) normalizeArgs(args []string) []string {
	out := make([]string, 0, len(args))
	afterTerminator, expectValue := false, false
	for _, arg := range args {
		if afterTerminator || expectValue {
			out = append(out, arg)
			expectValue = false
			continue
		}
		if arg == "--" {
			afterTerminator = true
			out = append(out, arg)
			continue
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" || strings.HasPrefix(arg, "---") {
			out = append(out, arg)
			continue
		}
		single := !strings.HasPrefix(arg, "--")
		stripped := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		name, hasEq := SplitFlagName(stripped)
		if spec, ok := f.byName[name]; ok {
			out = append(out, "--"+stripped)
			expectValue = !hasEq && !spec.isBool
		} else if single && len(name) > 1 {
			out = append(out, "--"+stripped)
		} else {
			out = append(out, arg)
		}
	}
	return out
}

func (f *FlagSet) Args() []string { return f.args }
func (f *FlagSet) NArg() int      { return len(f.args) }
func (f *FlagSet) Arg(i int) string {
	if i < 0 || i >= len(f.args) {
		return ""
	}
	return f.args[i]
}

func (f *FlagSet) Visit(fn func(*flag.Flag)) {
	names := make([]string, 0, len(f.visited))
	for name := range f.visited {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if spec := f.byName[name]; spec != nil {
			fn(&flag.Flag{Name: spec.name, Usage: spec.usage, DefValue: spec.defValue})
		}
	}
}

type kongBoolFlagMapper struct{ set func(string) error }

func (kongBoolFlagMapper) IsBool() bool { return true }
func (m kongBoolFlagMapper) Decode(ctx *kong.DecodeContext, _ reflect.Value) error {
	raw := "true"
	if ctx.Scan.Peek().Type == kong.FlagValueToken {
		tok, err := ctx.Scan.PopValue("bool")
		if err != nil {
			return err
		}
		raw = tok.String()
	}
	return m.set(raw)
}

type kongValueFlagMapper struct {
	name string
	set  func(string) error
}

func (m kongValueFlagMapper) Decode(ctx *kong.DecodeContext, _ reflect.Value) error {
	tok, err := ctx.Scan.PopValue("value")
	if err != nil {
		return err
	}
	if tok.IsEOL() {
		return fmt.Errorf("flag needs an argument: -%s", m.name)
	}
	return m.set(tok.String())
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

func isLegacySubBoolFlag(name string) bool {
	switch name {
	case "h", "help", "pinned", "json", "pretty", "quiet", "verbose", "dry-run", "all", "strict", "no-push":
		return true
	default:
		return false
	}
}

func NormalizeLegacySubFlags(args []string) []string {
	out := make([]string, 0, len(args))
	afterTerminator := false
	skipNext := false
	for _, a := range args {
		if afterTerminator {
			out = append(out, a)
			continue
		}
		if skipNext {
			out = append(out, a)
			skipNext = false
			continue
		}
		if a == "--" {
			afterTerminator = true
			out = append(out, a)
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			norm := a
			if strings.HasPrefix(a, "--") && len(a) > 2 {
				norm = a[1:]
			}
			out = append(out, norm)
			name, hasEq := SplitFlagName(strings.TrimLeft(norm, "-"))
			if !hasEq && !isLegacySubBoolFlag(name) {
				skipNext = true
			}
			continue
		}
		out = append(out, a)
	}
	return out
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

func isGlobalValueFlagWithoutEq(arg string) bool {
	switch arg {
	case "-port", "--port",
		"-server", "--server",
		"-project", "--project",
		"-remote-project", "--remote-project",
		"-token", "--token",
		"-ca-cert", "--ca-cert",
		"-profile", "--profile",
		"-remote-profile", "--remote-profile":
		return true
	default:
		return false
	}
}

// ExtractLangFlag scans leading CLI flags (before the first command token or "--")
// and returns the last explicit -lang / --lang value, skipping values of global value flags.
func ExtractLangFlag(args []string) string {
	lang := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return lang
		}
		if arg == "-lang" || arg == "--lang" {
			if i+1 < len(args) {
				lang = args[i+1]
				i++
			} else {
				lang = ""
			}
			continue
		}
		if val, ok := strings.CutPrefix(arg, "-lang="); ok {
			lang = val
			continue
		}
		if val, ok := strings.CutPrefix(arg, "--lang="); ok {
			lang = val
			continue
		}
		if isGlobalValueFlagWithoutEq(arg) {
			i++
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			return lang
		}
	}
	return lang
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
