package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/google/renameio/v2"

	"vernier/internal/agentcli/deskclient"
)

const defaultOpenSpecConfig = `schema: spec-driven

context: |
  Контракты поведения (OpenSpec), архитектурные решения (ADR) и карта C4.
rules:
  proposal:
    - В начале указывайте метаданные YAML с task (VRN-N) и adrs (список ADR-NNNN).
  specs:
    - Имена возможностей берите из openspec/architecture.yaml.
    - Для каждого требования используйте SHALL или MUST и проверяемые сценарии WHEN и THEN.
  design:
    - Покажите границы компонентов C4 и объясните последствия изменения.
  tasks:
    - Разделите реализацию и проверку. Согласуйте пути до записи.
`

const defaultOpenSpecArchitecture = `system: {id: app, name: Application}
people:
  - {id: developer, name: Разработчик}
containers:
  - {id: core, name: Основное приложение}
components:
  - id: main
    name: Базовый компонент
    container: core
    code: [.]
    capabilities: []
relations:
  - {from: developer, to: core, label: Использует и развивает}
`

type InitAction struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
}

const (
	GitHookBeginMarker         = "# BEGIN vernier managed hook"
	gitHookEndMarker           = "# END vernier managed hook"
	gitPrePushStdinBeginMarker = "# BEGIN vernier managed pre-push stdin"
	gitPrePushStdinEndMarker   = "# END vernier managed pre-push stdin"
	prePushStdinPreamble       = gitPrePushStdinBeginMarker + `
_vrn_pre_push_stdin=""
if [ ! -t 0 ]; then
  _vrn_pre_push_stdin="$(mktemp "${TMPDIR:-/tmp}/vrn-pre-push.XXXXXX")" || exit 1
  trap 'rm -f "$_vrn_pre_push_stdin"' EXIT HUP INT TERM
  cat > "$_vrn_pre_push_stdin"
  exec < "$_vrn_pre_push_stdin"
fi
` + gitPrePushStdinEndMarker
)

// RunInit initializes OpenSpec, harness hooks, checks starter, ignore rules, and optional port marker.
func RunInit(ctx context.Context, startDir string, opts InitOptions) (object, error) {
	if opts.PortSet && !isValidPort(opts.Port) {
		return nil, errors.New("порт должен быть в диапазоне 1..65535")
	}
	root, inGit, err := resolveRepoRoot(ctx, startDir)
	if err != nil {
		return nil, err
	}
	var warnings []string
	if !inGit {
		warnings = append(warnings, "Git-репозиторий не обнаружен; используется текущая директория")
		if opts.Shadow {
			return nil, errors.New("режим --shadow требует Git-репозиторий (.git/info/exclude)")
		}
		if opts.LocalOnly {
			return nil, errors.New("режим --local-only требует Git-репозиторий (.git/info/exclude)")
		}
		if opts.GitHooks {
			return nil, errors.New("режим --git-hooks требует Git-репозиторий")
		}
	}

	var actions []InitAction

	// 1. OpenSpec skeleton (never overwrite existing files).
	for _, tpl := range []struct {
		rel  string
		body string
	}{
		{rel: "openspec/config.yaml", body: defaultOpenSpecConfig},
		{rel: "openspec/architecture.yaml", body: defaultOpenSpecArchitecture},
	} {
		act, err := planOrCreateFile(root, tpl.rel, []byte(tpl.body), opts.DryRun)
		if err != nil {
			return nil, err
		}
		actions = append(actions, act)
	}

	// 2. Hook configurations strictly for agy (.agents/hooks.json) and codex (.codex/hooks.json).
	for _, rel := range []string{".agents/hooks.json", ".codex/hooks.json"} {
		act, err := planOrMergeHooksFile(root, rel, opts.DryRun)
		if err != nil {
			return nil, err
		}
		actions = append(actions, act)
	}

	// 3. Starter .vrn/checks.json if absent (never overwrite existing checks config).
	checksAct, err := planOrCreateStarterChecks(root, opts.DryRun)
	if err != nil {
		return nil, err
	}
	actions = append(actions, checksAct)

	// 4. Git ignore rules: .gitignore normally, .git/info/exclude with --local-only or --shadow.
	ignoreAct, err := planInitIgnoreAction(ctx, root, opts)
	if err != nil {
		return nil, err
	}
	actions = append(actions, ignoreAct)

	// 5. Optional project port marker (.vernier/port).
	if opts.PortSet {
		portAct, err := planOrWriteProjectPort(root, opts.Port, opts.DryRun)
		if err != nil {
			return nil, err
		}
		actions = append(actions, portAct)
	}

	// 6. Optional managed Git hooks (pre-commit, pre-push).
	if opts.GitHooks {
		gitActs, err := installGitHooksWithDryRun(ctx, root, opts.DryRun)
		if err != nil {
			return nil, err
		}
		actions = append(actions, gitActs...)
	}

	res := object{
		"ok":         true,
		"root":       root,
		"dry_run":    opts.DryRun,
		"local_only": opts.LocalOnly,
		"shadow":     opts.Shadow,
		"git_hooks":  opts.GitHooks,
		"actions":    actions,
	}
	if opts.PortSet {
		res["port"] = opts.Port
	}
	if len(warnings) > 0 {
		res["warnings"] = warnings
	}
	return res, nil
}

func planOrCreateStarterChecks(root string, dryRun bool) (InitAction, error) {
	var checks []map[string]any
	if info, err := os.Lstat(filepath.Join(root, "go.mod")); err == nil && info.Mode().IsRegular() {
		checks = []map[string]any{
			{
				"id":          "go-vet",
				"argv":        []string{"go", "vet", "./..."},
				"timeout_sec": 60,
				"required":    true,
			},
		}
	} else {
		checks = []map[string]any{}
	}
	raw, err := marshalPrettyJSON(map[string]any{"checks": checks})
	if err != nil {
		return InitAction{}, err
	}
	return planOrCreateFile(root, ".vrn/checks.json", raw, dryRun)
}

func InstallGitHooks(repoRoot string) ([]InitAction, error) {
	return installGitHooksWithDryRun(context.Background(), repoRoot, false)
}

func installGitHooksWithDryRun(ctx context.Context, repoRoot string, dryRun bool) ([]InitAction, error) {
	hooksDir, err := resolveGitHooksDir(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	specs := []struct {
		file  string
		event string
	}{
		{file: "pre-commit", event: "pre_commit"},
		{file: "pre-push", event: "pre_push"},
	}
	actions := make([]InitAction, 0, len(specs))
	for _, spec := range specs {
		act, err := planOrMergeGitHook(hooksDir, spec.file, spec.event, dryRun)
		if err != nil {
			return nil, err
		}
		actions = append(actions, act)
	}
	return actions, nil
}

func resolveGitHooksDir(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "rev-parse", "--git-path", "hooks")
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить каталог git hooks: %w", err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", errors.New("пустой путь к каталогу git hooks")
	}
	if !filepath.IsAbs(p) {
		return EnsureSafePath(root, filepath.ToSlash(p))
	}
	cleanAbs := filepath.Clean(p)
	if info, err := os.Lstat(cleanAbs); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("символическая ссылка запрещена: %s", cleanAbs)
	}
	return cleanAbs, nil
}

func managedGitHookBlock(event string) string {
	if event == "pre_push" {
		return fmt.Sprintf(`%s
if [ -n "${_vrn_pre_push_stdin:-}" ] && [ -r "$_vrn_pre_push_stdin" ]; then
  if command -v vrn >/dev/null 2>&1; then
    vrn hook --harness git --event pre_push < "$_vrn_pre_push_stdin" || exit $?
  elif [ -x ./bin/vrn ]; then
    ./bin/vrn hook --harness git --event pre_push < "$_vrn_pre_push_stdin" || exit $?
  fi
elif command -v vrn >/dev/null 2>&1; then
  vrn hook --harness git --event pre_push || exit $?
elif [ -x ./bin/vrn ]; then
  ./bin/vrn hook --harness git --event pre_push || exit $?
fi
%s`, GitHookBeginMarker, gitHookEndMarker)
	}
	return fmt.Sprintf(`%s
if command -v vrn >/dev/null 2>&1; then
  vrn hook --harness git --event %s || exit $?
elif [ -x ./bin/vrn ]; then
  ./bin/vrn hook --harness git --event %s || exit $?
fi
%s`, GitHookBeginMarker, event, event, gitHookEndMarker)
}

func replaceManagedBlock(text, beginMarker, endMarker, replacement string) (string, bool) {
	if i := strings.Index(text, beginMarker); i >= 0 {
		if j := strings.Index(text[i:], endMarker); j >= 0 {
			return text[:i] + replacement + text[i+j+len(endMarker):], true
		}
	}
	return text, false
}

func isPOSIXShellShebang(text string) (hasShebang, compatible bool) {
	first, _, _ := strings.Cut(text, "\n")
	if !strings.HasPrefix(first, "#!") {
		return false, true
	}
	f := strings.Fields(first[2:])
	return true, len(f) > 0 && (f[0] == "/bin/sh" || f[0] == "/bin/bash" ||
		(f[0] == "/usr/bin/env" && len(f) >= 2 && (f[1] == "sh" || f[1] == "bash")))
}

func hasForeignHookCode(text string) bool {
	for _, m := range [][2]string{{GitHookBeginMarker, gitHookEndMarker}, {gitPrePushStdinBeginMarker, gitPrePushStdinEndMarker}} {
		for next, ok := replaceManagedBlock(text, m[0], m[1], ""); ok; next, ok = replaceManagedBlock(text, m[0], m[1], "") {
			text = next
		}
	}
	for line := range strings.SplitSeq(text, "\n") {
		if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
			return true
		}
	}
	return false
}

func mergePrePushStdinPreamble(text string) string {
	hasShebang, ok := isPOSIXShellShebang(text)
	if !ok || !hasForeignHookCode(text) {
		return text
	}
	if updated, replaced := replaceManagedBlock(text, gitPrePushStdinBeginMarker, gitPrePushStdinEndMarker, prePushStdinPreamble); replaced {
		return updated
	}
	if hasShebang {
		if head, rest, found := strings.Cut(text, "\n"); found {
			return head + "\n" + prePushStdinPreamble + "\n" + rest
		}
		return text + "\n" + prePushStdinPreamble + "\n"
	}
	return prePushStdinPreamble + "\n" + text
}

func planOrMergeGitHook(hooksDir, hookName, event string, dryRun bool) (InitAction, error) {
	displayPath := ".git/hooks/" + hookName
	full, err := EnsureSafePath(hooksDir, hookName)
	if err != nil {
		return InitAction{}, err
	}
	block := managedGitHookBlock(event)

	var existing []byte
	var existingMode os.FileMode
	existed := true
	switch info, err := os.Lstat(full); {
	case errors.Is(err, os.ErrNotExist):
		existed = false
	case err != nil:
		return InitAction{}, err
	case !info.Mode().IsRegular():
		return InitAction{Path: displayPath, Action: "skip_conflict", Reason: "путь занят не обычным файлом"}, nil
	default:
		existingMode = info.Mode()
		if existing, err = os.ReadFile(full); err != nil {
			return InitAction{}, err
		}
	}

	updated, action := "#!/bin/sh\n"+block+"\n", "create"
	if existed {
		action = "merge"
		origText := string(existing)
		var replaced bool
		if updated, replaced = replaceManagedBlock(origText, GitHookBeginMarker, gitHookEndMarker, block); !replaced {
			updated = origText
			if updated != "" && !strings.HasSuffix(updated, "\n") {
				updated += "\n"
			}
			if updated != "" && !strings.HasSuffix(updated, "\n\n") {
				updated += "\n"
			}
			updated += block + "\n"
		}
		if event == "pre_push" {
			updated = mergePrePushStdinPreamble(updated)
		}
		if updated == origText && existingMode&0o111 != 0 {
			return InitAction{Path: displayPath, Action: "unchanged"}, nil
		}
	}
	if !dryRun {
		if err := AtomicWriteFile(full, []byte(updated), 0o755); err != nil {
			return InitAction{}, err
		}
	}
	return InitAction{Path: displayPath, Action: action}, nil
}

func resolveRepoRoot(ctx context.Context, startDir string) (string, bool, error) {
	absStart, err := filepath.Abs(startDir)
	if err != nil {
		return "", false, err
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--show-toplevel")
	cmd.Dir = absStart
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		resolved, evalErr := filepath.EvalSymlinks(absStart)
		if evalErr == nil {
			return resolved, false, nil
		}
		return absStart, false, nil
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return absStart, false, nil
	}
	if resolved, evalErr := filepath.EvalSymlinks(root); evalErr == nil {
		root = resolved
	}
	return root, true, nil
}

func resolveGitExcludePath(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--git-path", "info/exclude")
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить .git/info/exclude: %w", err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", errors.New("пустой путь .git/info/exclude")
	}
	if !filepath.IsAbs(p) {
		return EnsureSafePath(root, filepath.ToSlash(p))
	}
	// Worktree: git-path points inside the common git dir. Verify no symlink on info/exclude itself.
	gitCommonCmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "rev-parse", "--git-common-dir")
	gitCommonCmd.Dir = root
	gitCommonCmd.Env = cmd.Env
	commonOut, err := gitCommonCmd.Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить git-common-dir: %w", err)
	}
	commonDir := strings.TrimSpace(string(commonOut))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(root, commonDir)
	}
	return EnsureSafePath(commonDir, "info/exclude")
}

func planOrCreateFile(root, rel string, content []byte, dryRun bool) (InitAction, error) {
	full, err := EnsureSafePath(root, rel)
	if err != nil {
		return InitAction{}, err
	}
	info, err := os.Lstat(full)
	if err == nil {
		if !info.Mode().IsRegular() {
			return InitAction{Path: rel, Action: "skip_conflict", Reason: "путь занят не обычным файлом"}, nil
		}
		return InitAction{Path: rel, Action: "unchanged"}, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return InitAction{}, err
	}
	if !dryRun {
		if err := AtomicWriteFile(full, content, 0o644); err != nil {
			return InitAction{}, err
		}
	}
	return InitAction{Path: rel, Action: "create"}, nil
}

func planOrMergeIgnoreAbs(fullPath, displayPath string, requiredLines []string, dryRun bool) (InitAction, error) {
	info, err := os.Lstat(fullPath)
	existed := true
	var existing []byte
	if errors.Is(err, os.ErrNotExist) {
		existed = false
	} else if err != nil {
		return InitAction{}, err
	} else if !info.Mode().IsRegular() {
		return InitAction{Path: displayPath, Action: "skip_conflict", Reason: "путь занят не обычным файлом"}, nil
	} else {
		existing, err = os.ReadFile(fullPath)
		if err != nil {
			return InitAction{}, err
		}
	}

	present := map[string]bool{}
	hasHeader := false
	const header = "# Vernier local artifacts"
	for line := range strings.SplitSeq(string(existing), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == header {
			hasHeader = true
		}
		if trimmed != "" {
			present[trimmed] = true
		}
	}
	var missing []string
	for _, req := range requiredLines {
		if !present[req] {
			missing = append(missing, req)
		}
	}
	if len(missing) == 0 {
		return InitAction{Path: displayPath, Action: "unchanged"}, nil
	}

	var buf bytes.Buffer
	buf.Write(existing)
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		buf.WriteByte('\n')
	}
	if !hasHeader {
		if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n\n")) {
			buf.WriteByte('\n')
		}
		buf.WriteString(header + "\n")
	}
	for _, line := range missing {
		buf.WriteString(line + "\n")
	}

	action := "merge"
	if !existed {
		action = "create"
	}
	if !dryRun {
		if err := AtomicWriteFile(fullPath, buf.Bytes(), 0o644); err != nil {
			return InitAction{}, err
		}
	}
	return InitAction{Path: displayPath, Action: action}, nil
}

func marshalPrettyJSON(v any) ([]byte, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// EnsureSafePath verifies that relPath stays inside baseDir and that no existing
// path component beneath baseDir is a symbolic link.
func EnsureSafePath(baseDir, relPath string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(absBase); err == nil {
		absBase = resolved
	}
	cleanRel := filepath.Clean(filepath.FromSlash(relPath))
	if cleanRel == "." || cleanRel == "" || filepath.IsAbs(cleanRel) || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("небезопасный относительный путь: %s", relPath)
	}
	cur := absBase
	parts := strings.Split(cleanRel, string(filepath.Separator))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", fmt.Errorf("выход за пределы каталога запрещён: %s", relPath)
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("символическая ссылка запрещена: %s", relPath)
		}
	}
	relCheck, err := filepath.Rel(absBase, cur)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("путь выходит за пределы каталога: %s", relPath)
	}
	return cur, nil
}

func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return renameio.WriteFile(path, data, perm)
}

func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type object = deskclient.Object
