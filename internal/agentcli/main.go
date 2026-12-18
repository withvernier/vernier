package agentcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alecthomas/kong"

	"vernier/internal/hook"
	"vernier/internal/i18n"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

var partKey = regexp.MustCompile("^R[1-9][0-9]?$")
var taskKey = regexp.MustCompile("^VRN-[1-9][0-9]*$")
var taskPartKey = regexp.MustCompile("^VRN-[1-9][0-9]*:R[1-9][0-9]?$")

func flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

// RunAgent executes strictly the unprivileged `vrn agent` / `vrn-agent` command tree.
func RunAgent(ctx context.Context, prog string, args []string, in io.Reader, out io.Writer) error {
	return runWithProgram(ctx, prog, args, in, out)
}

// IsHookExit reports whether err carries a structured hook exit code and stderr payload.
func IsHookExit(err error) (code int, stderr string, ok bool) {
	var exitErr *hookExitError
	if errors.As(err, &exitErr) {
		return exitErr.code, exitErr.stderr, true
	}
	return 0, "", false
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	return runWithProgram(ctx, os.Args[0], args, in, out)
}

func runWithProgram(ctx context.Context, prog string, args []string, in io.Reader, out io.Writer) error {
	if len(args) > 0 && args[0] == "agent" {
		args = args[1:]
	} else if filepath.Base(prog) == "vrn" && len(args) > 0 && args[0] != "-h" && args[0] != "--help" {
		return errors.New(usage)
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	loc := ResolveCLILocale(ExtractLangFlag(args))
	if cmd, rest, pretty := splitCommandFlagsAndArgs(args); cmd != "" {
		if operatorOnlyCommands[cmd] {
			return errors.New(i18n.T(loc, "cli.error.operator_only", "cmd", cmd))
		}
		if _, isPassthrough := passthroughCommandHelp[cmd]; isPassthrough && wantsHelp(rest) {
			return printPassthroughHelpLocalized(out, cmd, loc)
		}
		if cmd == "search" && isVikingSearchArgs(rest) {
			res, err := vikingResourceCommand(ctx, rest)
			rc := &cliContext{out: out, pretty: pretty}
			return rc.writeJSON(res, err)
		}
		if cmd == "intake" || cmd == "fleet" {
			return runCoordinatorAgentCLI(ctx, cmd, args, rest, pretty, out)
		}
	}

	cliName := "vrn agent"
	if filepath.Base(prog) == "vrn-agent" {
		cliName = "vrn-agent"
	}
	var cli CLI
	exited := false
	exitCode := 0
	parser, err := kong.New(
		&cli,
		kong.Name(cliName),
		kong.Description(i18n.T(loc, "cli.agent.description")),
		kong.Writers(out, io.Discard),
		kong.WithHyphenPrefixedParameters(true),
		kong.Exit(func(code int) {
			exited = true
			exitCode = code
		}),
	)
	if err != nil {
		return err
	}

	norm := normalizeLegacyFlags(args)
	kctx, err := parser.Parse(norm)
	if exited {
		if exitCode == 0 {
			return nil
		}
		return errors.New(usage)
	}
	if err != nil {
		if cmd := firstCommandToken(args); cmd != "" {
			if suggestion := SuggestCommand(cmd, publicAgentCommands); suggestion != "" {
				return fmt.Errorf("%w; %s", err, i18n.T(loc, "cli.error.did_you_mean", "suggestion", suggestion))
			}
		}
		return err
	}
	if cli.Port < 1 || cli.Port > 65535 {
		return errors.New(usage)
	}

	c := local(cli.Port)
	defer c.http.CloseIdleConnections()

	return kctx.Run(&cliContext{
		ctx:    ctx,
		in:     in,
		out:    out,
		pretty: cli.Pretty,
		client: c,
	})
}

type compactSpec struct {
	Name              string   `json:"name"`
	Path              string   `json:"path"`
	RequirementsCount int      `json:"requirements_count"`
	ScenariosCount    int      `json:"scenarios_count"`
	Requirements      []string `json:"requirements,omitempty"`
}

type compactADR struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status,omitempty"`
	Path   string `json:"path"`
}

type compactComponent struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Container    string   `json:"container"`
	Capabilities []string `json:"capabilities"`
	CodeCount    int      `json:"code_count"`
	TracesCount  int      `json:"traces_count"`
}

type compactArchitecture struct {
	System         openspec.Entity    `json:"system"`
	People         []openspec.Entity  `json:"people"`
	External       []openspec.Entity  `json:"external"`
	Containers     []openspec.Entity  `json:"containers"`
	Components     []compactComponent `json:"components"`
	RelationsCount int                `json:"relations_count"`
	TracesCount    int                `json:"traces_count"`
}

func compactSpecs(specs []openspec.Spec, includeRequirements bool) []compactSpec {
	out := make([]compactSpec, 0, len(specs))
	for _, s := range specs {
		var names []string
		if includeRequirements {
			names = make([]string, 0, len(s.Requirements))
		}
		scenarios := 0
		for _, r := range s.Requirements {
			if includeRequirements {
				names = append(names, r.Name)
			}
			scenarios += len(r.Scenarios)
		}
		out = append(out, compactSpec{Name: s.Name, Path: s.Path, RequirementsCount: len(s.Requirements), ScenariosCount: scenarios, Requirements: names})
	}
	return out
}

func compactADRs(adrs []openspec.ADR) []compactADR {
	out := make([]compactADR, 0, len(adrs))
	for _, a := range adrs {
		out = append(out, compactADR{ID: a.ID, Title: a.Title, Status: a.Status, Path: a.Path})
	}
	return out
}

func compactArchitectureView(arch openspec.Architecture) compactArchitecture {
	traceCounts := make(map[string]int, len(arch.Components))
	for _, t := range arch.Traces {
		traceCounts[t.Component]++
	}
	comps := make([]compactComponent, 0, len(arch.Components))
	for _, c := range arch.Components {
		comps = append(comps, compactComponent{ID: c.ID, Name: c.Name, Container: c.Container, Capabilities: c.Capabilities, CodeCount: len(c.Code), TracesCount: traceCounts[c.ID]})
	}
	return compactArchitecture{
		System: arch.System, People: arch.People, External: arch.External, Containers: arch.Containers,
		Components: comps, RelationsCount: len(arch.Relations), TracesCount: len(arch.Traces),
	}
}

func specListCommand(args []string) (object, error) {
	full, key, err := parseCatalogFullArgs(args, false)
	if err != nil || key != "" {
		return nil, fmt.Errorf("%s", usage)
	}
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	if full {
		return object{"specs": catalog.Specs, "changes": catalog.Changes}, nil
	}
	return object{"compact": true, "specs": compactSpecs(catalog.Specs, true), "changes": catalog.Changes}, nil
}

func archTraceCommand(args []string) (object, error) {
	full, key, err := parseCatalogFullArgs(args, true)
	if err != nil {
		return nil, err
	}
	catalog, err := openspec.Load(".")
	if err != nil {
		return nil, err
	}
	if key == "" {
		if full {
			return object{"architecture": catalog.Architecture}, nil
		}
		return object{"compact": true, "architecture": compactArchitectureView(catalog.Architecture)}, nil
	}
	return traceView(catalog, key, full)
}

func vikingResourceCommand(ctx context.Context, args []string) (object, error) {
	mode, uri, err := parseVikingSearchArgs(args)
	if err != nil {
		return nil, err
	}
	if err := validateVikingResourceURI(uri, ""); err != nil {
		return nil, err
	}
	if mode == "read" && strings.HasSuffix(uri, "/") {
		return nil, errors.New("некорректный URI ресурса viking://resources/: для чтения L2 требуется URI файла")
	}
	if res, handled, lerr := localVikingResource(ctx, mode, uri); handled {
		return res, lerr
	}
	return nil, errors.New("поддерживается только локальное чтение ресурсов текущего репозитория viking://resources/git/local-.../")
}

func resolveLocalVikingURI(ctx context.Context, uri string) (scope, repoRoot, relPath string, isLocalPrefix bool, err error) {
	decoded, err := decodeVikingURI(uri, "")
	if err != nil {
		return "", "", "", false, err
	}
	rest, ok := strings.CutPrefix(decoded, vikingResourcePrefix+"git/")
	if !ok {
		return "", "", "", false, nil
	}
	projectID, tail, _ := strings.Cut(rest, "/")
	if !strings.HasPrefix(projectID, "local-") {
		return "", "", "", false, nil
	}
	topLevel, err := gitResolveTopLevel(ctx, ".")
	if err != nil {
		return "", "", "", true, errors.New("локальное чтение viking:// доступно только внутри Git-репозитория проекта")
	}
	if !matchesLocalRepoProjectID(ctx, topLevel, projectID) {
		return "", "", "", true, errors.New("доступ к ресурсу viking:// запрещён: project_id не соответствует текущему репозиторию")
	}
	return vikingResourcePrefix + "git/" + projectID + "/", topLevel, strings.TrimSuffix(tail, "/"), true, nil
}

func matchesLocalRepoProjectID(ctx context.Context, topLevel, projectID string) bool {
	roots := []string{topLevel}
	tCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	gitOut := func(args ...string) string {
		cmd := exec.CommandContext(tCtx, "git", append([]string{"-C", topLevel, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		raw, _ := cmd.Output()
		return strings.TrimSpace(string(raw))
	}
	if commonDir := gitOut("rev-parse", "--git-common-dir"); commonDir != "" {
		if !filepath.IsAbs(commonDir) {
			commonDir = filepath.Join(topLevel, commonDir)
		}
		if resolved, err := filepath.EvalSymlinks(commonDir); err == nil {
			commonDir = resolved
		}
		if filepath.Base(commonDir) == ".git" {
			if mainRoot := filepath.Dir(commonDir); mainRoot != "" && !slices.Contains(roots, mainRoot) {
				roots = append(roots, mainRoot)
			}
		}
	}
	branches := []string{"main", "master"}
	for line := range strings.SplitSeq(gitOut("for-each-ref", "--format=%(refname:short)", "refs/heads"), "\n") {
		if b := strings.TrimSpace(line); b != "" && !slices.Contains(branches, b) {
			branches = append(branches, b)
		}
	}
	if cur := gitOut("symbolic-ref", "--short", "-q", "HEAD"); cur != "" && !slices.Contains(branches, cur) {
		branches = append(branches, cur)
	}
	for _, r := range roots {
		for _, b := range branches {
			if fmt.Sprintf("local-%x", sha256.Sum256([]byte(r+"\x00"+b))) == projectID {
				return true
			}
		}
	}
	return false
}

const maxLocalVikingReadBytes = 256 << 10

func localVikingResource(ctx context.Context, mode, uri string) (object, bool, error) {
	scope, repoRoot, relPath, isLocal, err := resolveLocalVikingURI(ctx, uri)
	if !isLocal || err != nil {
		return nil, isLocal, err
	}
	absRoot, absPath, cleanRel, info, err := resolveSafeLocalVikingPath(repoRoot, relPath)
	if err != nil {
		return nil, true, err
	}
	switch mode {
	case "ls", "tree":
		if !info.IsDir() {
			return nil, true, fmt.Errorf("для режима %s требуется URI каталога", mode)
		}
		entries, err := listLocalVikingEntries(absRoot, absPath, scope, mode == "tree")
		if err != nil {
			return nil, true, err
		}
		return object{"uri": uri, "scope": scope, "mode": mode, "source": "local", "entries": entries}, true, nil
	case "read":
		if info.IsDir() {
			return nil, true, errors.New("некорректный URI ресурса viking://resources/: для чтения L2 требуется URI файла")
		}
		content, err := readLocalVikingFile(ctx, absPath, info)
		if err != nil {
			return nil, true, err
		}
		return object{"uri": uri, "scope": scope, "level": "L2", "mode": mode, "source": "local", "content": content}, true, nil
	default:
		level := "L1"
		if mode == "abstract" {
			level = "L0"
		}
		if info.IsDir() {
			entries, err := listLocalVikingEntries(absRoot, absPath, scope, false)
			if err != nil {
				return nil, true, err
			}
			return object{"uri": uri, "scope": scope, "level": level, "mode": mode, "source": "local", "content": formatLocalDirTier(cleanRel, entries, mode == "abstract")}, true, nil
		}
		body, err := readLocalVikingFile(ctx, absPath, info)
		if err != nil {
			return nil, true, err
		}
		absText, ovText := formatLocalVikingTiers(cleanRel, body)
		content := ovText
		if mode == "abstract" {
			content = absText
		}
		return object{"uri": uri, "scope": scope, "level": level, "mode": mode, "source": "local", "content": content}, true, nil
	}
}

func checkLocalVikingRelPath(rel string) error {
	if !fs.ValidPath(rel) {
		return errors.New("некорректный путь ресурса viking://")
	}
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || seg == ".git" || seg == ".worktrees" {
			return errors.New("доступ к служебному пути репозитория запрещён")
		}
	}
	lower := strings.ToLower(rel)
	base := path.Base(lower)
	if base == "operator.token" || base == "connector.token" || lower == ".agents/hooks.json" || lower == ".codex/hooks.json" {
		return errors.New("доступ к чувствительному файлу запрещён")
	}
	if _, sensitive := hook.CheckSensitivePath(rel); sensitive {
		return errors.New("доступ к чувствительному файлу запрещён")
	}
	return nil
}

func resolveSafeLocalVikingPath(repoRoot, relPath string) (string, string, string, os.FileInfo, error) {
	absRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return "", "", "", nil, errors.New("не удалось разрешить корень репозитория")
	}
	candidate := absRoot
	if relPath != "" {
		if err := checkLocalVikingRelPath(relPath); err != nil {
			return "", "", "", nil, err
		}
		candidate = filepath.Join(absRoot, filepath.FromSlash(relPath))
	}
	if _, err := os.Lstat(candidate); err != nil {
		return "", "", "", nil, errors.New("ресурс не найден в локальном репозитории")
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", "", "", nil, errors.New("не удалось безопасно разрешить путь ресурса")
	}
	rel, err := filepath.Rel(absRoot, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", "", nil, errors.New("доступ к пути вне корня репозитория запрещён")
	}
	cleanRel := filepath.ToSlash(rel)
	if cleanRel == "." {
		cleanRel = ""
	} else if err := checkLocalVikingRelPath(cleanRel); err != nil {
		return "", "", "", nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", "", "", nil, errors.New("ресурс недоступен для чтения")
	}
	return absRoot, resolved, cleanRel, info, nil
}

func readLocalVikingFile(ctx context.Context, absPath string, info os.FileInfo) (string, error) {
	if !info.Mode().IsRegular() {
		return "", errors.New("чтение доступно только для обычных файлов")
	}
	f, err := os.Open(absPath)
	if err != nil {
		return "", errors.New("не удалось открыть локальный ресурс")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxLocalVikingReadBytes+1))
	if err != nil {
		return "", errors.New("не удалось прочитать локальный ресурс")
	}
	truncated := len(raw) > maxLocalVikingReadBytes
	if truncated {
		raw = raw[:maxLocalVikingReadBytes]
		for len(raw) > 0 && !utf8.Valid(raw) {
			raw = raw[:len(raw)-1]
		}
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return "", errors.New("бинарные файлы не поддерживаются для текстового чтения viking://")
	}
	text := string(raw)
	if truncated {
		text += "\n...[truncated]"
	}
	redacted, _, err := security.Redact(ctx, text)
	if err != nil {
		return "", errors.New("не удалось проверить содержимое файла на секреты")
	}
	return redacted, nil
}
