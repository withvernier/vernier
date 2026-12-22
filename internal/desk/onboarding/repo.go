package onboarding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/openspec"
)

const (
	onboardingShadowBegin = "# >>> vernier shadow >>>"
	onboardingShadowEnd   = "# <<< vernier shadow <<<"

	onboardingGitHookBegin      = "# BEGIN vernier managed hook"
	onboardingGitHookEnd        = "# END vernier managed hook"
	onboardingPrePushStdinBegin = "# BEGIN vernier managed pre-push stdin"
	onboardingPrePushStdinEnd   = "# END vernier managed pre-push stdin"

	onboardingPrePushStdinBlock = onboardingPrePushStdinBegin + "\n_vrn_pre_push_stdin=\"\"\nif [ ! -t 0 ]; then\n" +
		"  _vrn_pre_push_stdin=\"$(mktemp \"${TMPDIR:-/tmp}/vrn-pre-push.XXXXXX\")\" || exit 1\n" +
		"  trap 'rm -f \"$_vrn_pre_push_stdin\"' EXIT HUP INT TERM\n" +
		"  cat > \"$_vrn_pre_push_stdin\"\n  exec < \"$_vrn_pre_push_stdin\"\nfi\n" + onboardingPrePushStdinEnd

	onboardingDefaultOpenSpecConfig = `schema: spec-driven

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

	onboardingDefaultArchYAML = `system: {id: app, name: Application}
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

	onboardingDefaultADRReadme = "# Architectural Decision Records (ADR)\n\n" +
		"Document core architectural boundaries, invariants, and trade-offs as `ADR-NNNN-<slug>.md`.\n"
)

var onboardingShadowExcludeEntries = []string{
	"openspec/",
	".vernier/",
	".vrn/",
	".vrn-agent/",
	".ctx/",
	".agents/hooks.json",
	".codex/hooks.json",
	".worktrees/",
	".ctxignore",
}

func (a *Service) inspectOnboardingRepo(ctx context.Context, homeDir string) OnboardingRepoStatus {
	repoPath, isDemo := a.RepoPath, a.Demo
	st := OnboardingRepoStatus{
		RepoPath:          repoPath,
		IsDemo:            isDemo,
		DetectedLanguages: []string{},
		RecommendedMode:   ModeLocalOnly,
	}
	if repoPath != "" {
		st.RepoName = filepath.Base(repoPath)
	} else if isDemo {
		st.RepoName = "demo"
	}
	st.Dismissed = readOnboardingDismissed(homeDir, repoPath, a.Project)
	if repoPath == "" {
		return st
	}

	st.IsGitRepo = isGitRepoDir(ctx, repoPath)
	st.HasVernierDir = dirOrFileExists(filepath.Join(repoPath, ".vernier"))
	st.HasC4Architecture = regularFileExists(filepath.Join(repoPath, "openspec", "architecture.yaml"))
	st.HasADRs = dirHasMarkdownOrFiles(filepath.Join(repoPath, "docs", "adr"))
	st.HasOpenSpec = dirHasMarkdownOrFiles(filepath.Join(repoPath, "openspec", "specs")) ||
		regularFileExists(filepath.Join(repoPath, "openspec", "config.yaml"))
	st.HasHooks = regularFileExists(filepath.Join(repoPath, ".agents", "hooks.json")) ||
		regularFileExists(filepath.Join(repoPath, ".codex", "hooks.json"))

	st.RepoInitialized = st.HasVernierDir || st.HasC4Architecture || st.HasADRs || st.HasOpenSpec
	if !st.IsGitRepo || st.HasC4Architecture || st.HasADRs || st.HasOpenSpec {
		st.RecommendedMode = ModeTracked
	} else {
		st.RecommendedMode = ModeLocalOnly
	}

	if boot, err := openspec.BootstrapArchitecture(repoPath, openspec.BootstrapOptions{}); err == nil {
		st.DetectedLanguages = slices.Clone(boot.Stack.Languages)
		st.DetectedComponents = len(boot.Components)
	}
	return st
}

func (a *Service) InitRepo(ctx context.Context, req OnboardingInitRepoRequest) (OnboardingInitRepoResponse, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = ModeLocalOnly
	}
	if mode != ModeLocalOnly && mode != ModeTracked {
		return OnboardingInitRepoResponse{}, ValidationError("Укажите режим инициализации: local_only или tracked")
	}

	repoPath, isDemo := a.RepoPath, a.Demo
	if isDemo || strings.TrimSpace(repoPath) == "" {
		return OnboardingInitRepoResponse{}, ValidationError("Инициализация репозитория доступна только для открытого рабочего проекта")
	}
	inGit := isGitRepoDir(ctx, repoPath)
	if mode == ModeLocalOnly && !inGit {
		return OnboardingInitRepoResponse{}, ValidationError("Режим local_only требует Git-репозиторий (.git/info/exclude)")
	}

	bootstrapC4 := req.BootstrapC4 == nil || *req.BootstrapC4
	archYAML, policyYAML, detectedLangs, components := detectOnboardingBootstrap(repoPath, bootstrapC4)
	actions, gitignoreImpact, excludedPaths, err := runOnboardingInitPlan(
		ctx, repoPath, mode, req.DryRun, req.IncludeGitHooks && inGit, archYAML, policyYAML,
	)
	if err != nil {
		return OnboardingInitRepoResponse{}, err
	}

	created := []string{}
	updated := []string{}
	for _, act := range actions {
		switch act.Action {
		case "create":
			created = append(created, act.Path)
		case "merge", "update":
			updated = append(updated, act.Path)
		}
	}

	status, err := a.Status(ctx)
	if err != nil {
		return OnboardingInitRepoResponse{}, err
	}
	return OnboardingInitRepoResponse{
		OK: true, Mode: mode, DryRun: req.DryRun, RepoPath: repoPath,
		GitignoreImpact: gitignoreImpact, ExcludedPaths: excludedPaths,
		DetectedLanguages: detectedLangs, Components: components,
		Actions: actions, CreatedFiles: created, UpdatedFiles: updated, Status: status,
	}, nil
}

func detectOnboardingBootstrap(repoPath string, bootstrapC4 bool) (string, string, []string, []openspec.BootstrapComponentSummary) {
	archYAML := onboardingDefaultArchYAML
	policyYAML := ""
	langs := []string{}
	components := []openspec.BootstrapComponentSummary{}
	if boot, err := openspec.BootstrapArchitecture(repoPath, openspec.BootstrapOptions{}); err == nil {
		langs = slices.Clone(boot.Stack.Languages)
		components = slices.Clone(boot.Components)
		if bootstrapC4 && strings.TrimSpace(boot.ArchitectureYAML) != "" {
			archYAML = boot.ArchitectureYAML
		}
		if bootstrapC4 && strings.TrimSpace(boot.PolicyYAML) != "" {
			policyYAML = boot.PolicyYAML
		}
	}
	return archYAML, policyYAML, langs, components
}

func runOnboardingInitPlan(
	ctx context.Context,
	repoPath, mode string,
	dryRun, includeGitHooks bool,
	archYAML, policyYAML string,
) ([]OnboardingInitAction, string, []string, error) {
	trackedFiles := mode == ModeTracked
	actions := make([]OnboardingInitAction, 0, 10)
	add := func(act OnboardingInitAction, err error) error {
		if err != nil {
			return err
		}
		actions = append(actions, act)
		return nil
	}

	if err := add(planOrCreateOnboardingFile(repoPath, "openspec/config.yaml", []byte(onboardingDefaultOpenSpecConfig), trackedFiles, dryRun)); err != nil {
		return nil, "", nil, err
	}
	if err := add(planOrCreateOnboardingFile(repoPath, "openspec/architecture.yaml", []byte(archYAML), trackedFiles, dryRun)); err != nil {
		return nil, "", nil, err
	}
	if policyYAML != "" {
		if err := add(planOrCreateOnboardingFile(repoPath, ".vernier/policy.yaml", []byte(policyYAML), trackedFiles, dryRun)); err != nil {
			return nil, "", nil, err
		}
	}
	if trackedFiles && !dirHasMarkdownOrFiles(filepath.Join(repoPath, "docs", "adr")) {
		if err := add(planOrCreateOnboardingFile(repoPath, "docs/adr/README.md", []byte(onboardingDefaultADRReadme), true, dryRun)); err != nil {
			return nil, "", nil, err
		}
	}
	if err := add(planOrCreateHooksFile(repoPath, ".agents/hooks.json", "agy", trackedFiles, dryRun)); err != nil {
		return nil, "", nil, err
	}
	if err := add(planOrCreateHooksFile(repoPath, ".codex/hooks.json", "codex", trackedFiles, dryRun)); err != nil {
		return nil, "", nil, err
	}
	if err := add(planOrCreateStarterChecksFile(repoPath, trackedFiles, dryRun)); err != nil {
		return nil, "", nil, err
	}

	gitignoreImpact := "none"
	excludedPaths := []string{}
	if mode == ModeLocalOnly {
		excludedPaths = slices.Clone(onboardingShadowExcludeEntries)
		excludePath, err := resolveOnboardingGitExclude(ctx, repoPath)
		if err != nil {
			return nil, "", nil, err
		}
		if err := add(planOrMergeShadowExcludeFile(excludePath, dryRun)); err != nil {
			return nil, "", nil, err
		}
	} else {
		act, err := planOrMergeGitignoreFile(repoPath, dryRun)
		if err != nil {
			return nil, "", nil, err
		}
		gitignoreImpact = act.Action
		actions = append(actions, act)
	}

	if includeGitHooks {
		hooksDir, err := resolveOnboardingGitHooksDir(ctx, repoPath)
		if err != nil {
			return nil, "", nil, err
		}
		for _, spec := range []struct{ file, event string }{
			{file: "pre-commit", event: "pre_commit"},
			{file: "pre-push", event: "pre_push"},
		} {
			if err := add(planOrMergeOnboardingGitHook(hooksDir, spec.file, spec.event, dryRun)); err != nil {
				return nil, "", nil, err
			}
		}
	}
	return actions, gitignoreImpact, excludedPaths, nil
}

func planOrCreateOnboardingFile(root, rel string, content []byte, tracked, dryRun bool) (OnboardingInitAction, error) {
	full, err := ensureSafeOnboardingPath(root, rel)
	if err != nil {
		return OnboardingInitAction{}, err
	}
	info, err := os.Lstat(full)
	if err == nil {
		if !info.Mode().IsRegular() {
			return OnboardingInitAction{Path: rel, Action: "skip_conflict", Tracked: tracked, Reason: "путь занят не обычным файлом"}, nil
		}
		return OnboardingInitAction{Path: rel, Action: "unchanged", Tracked: tracked}, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return OnboardingInitAction{}, err
	}
	if !dryRun {
		if err := atomicWriteOnboardingFile(full, content, 0o644); err != nil {
			return OnboardingInitAction{}, err
		}
	}
	return OnboardingInitAction{
		Path: rel, Action: "create", Tracked: tracked, Preview: truncateOnboardingPreview(string(content)),
	}, nil
}

func planOrCreateStarterChecksFile(root string, tracked, dryRun bool) (OnboardingInitAction, error) {
	checks := []map[string]any{}
	if regularFileExists(filepath.Join(root, "go.mod")) {
		checks = append(checks, map[string]any{
			"id": "go-vet", "argv": []string{"go", "vet", "./..."}, "timeout_sec": 60, "required": true,
		})
	}
	raw, err := json.MarshalIndent(map[string]any{"checks": checks}, "", "  ")
	if err != nil {
		return OnboardingInitAction{}, err
	}
	return planOrCreateOnboardingFile(root, ".vrn/checks.json", append(raw, '\n'), tracked, dryRun)
}

func planOrCreateHooksFile(root, rel, harness string, tracked, dryRun bool) (OnboardingInitAction, error) {
	full, err := ensureSafeOnboardingPath(root, rel)
	if err != nil {
		return OnboardingInitAction{}, err
	}
	if info, lerr := os.Lstat(full); lerr == nil {
		if !info.Mode().IsRegular() {
			return OnboardingInitAction{Path: rel, Action: "skip_conflict", Tracked: tracked, Reason: "путь занят не обычным файлом"}, nil
		}
		return OnboardingInitAction{Path: rel, Action: "unchanged", Tracked: tracked}, nil
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return OnboardingInitAction{}, lerr
	}

	var doc map[string]any
	if harness == "agy" {
		doc = map[string]any{
			"vernier": map[string]any{
				"SessionStart":  []any{map[string]any{"type": "command", "command": "vrn hook --harness agy --event session_start", "timeout": 15}},
				"PreInvocation": []any{map[string]any{"type": "command", "command": "vrn hook --harness agy --event before_turn", "timeout": 15}},
				"PreToolUse":    []any{map[string]any{"matcher": "run_command|edit_file|write_file", "hooks": []any{map[string]any{"type": "command", "command": "vrn hook --harness agy --event pre_tool", "timeout": 15}}}},
				"PostToolUse":   []any{map[string]any{"matcher": "run_command|edit_file|write_file", "hooks": []any{map[string]any{"type": "command", "command": "vrn hook --harness agy --event post_tool", "timeout": 15}}}},
				"Stop":          []any{map[string]any{"type": "command", "command": "vrn hook --harness agy --event stop", "timeout": 120}},
			},
		}
	} else {
		doc = map[string]any{
			"hooks": map[string]any{
				"SessionStart":     []any{map[string]any{"matcher": "", "hooks": []any{map[string]any{"type": "command", "command": "vrn hook --harness codex --event session_start", "timeout": 15}}}},
				"UserPromptSubmit": []any{map[string]any{"matcher": "", "hooks": []any{map[string]any{"type": "command", "command": "vrn hook --harness codex --event before_turn", "timeout": 15}}}},
				"PreToolUse":       []any{map[string]any{"matcher": "*", "hooks": []any{map[string]any{"type": "command", "command": "vrn hook --harness codex --event pre_tool", "timeout": 15}}}},
				"PostToolUse":      []any{map[string]any{"matcher": "*", "hooks": []any{map[string]any{"type": "command", "command": "vrn hook --harness codex --event post_tool", "timeout": 15}}}},
				"Stop":             []any{map[string]any{"matcher": "", "hooks": []any{map[string]any{"type": "command", "command": "vrn hook --harness codex --event stop", "timeout": 120}}}},
			},
		}
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return OnboardingInitAction{}, err
	}
	raw = append(raw, '\n')
	if !dryRun {
		if err := atomicWriteOnboardingFile(full, raw, 0o644); err != nil {
			return OnboardingInitAction{}, err
		}
	}
	return OnboardingInitAction{Path: rel, Action: "create", Tracked: tracked, Preview: truncateOnboardingPreview(string(raw))}, nil
}

func planOrMergeShadowExcludeFile(fullPath string, dryRun bool) (OnboardingInitAction, error) {
	const display = ".git/info/exclude"
	info, err := os.Lstat(fullPath)
	existed := true
	var existing []byte
	if errors.Is(err, os.ErrNotExist) {
		existed = false
	} else if err != nil {
		return OnboardingInitAction{}, err
	} else if !info.Mode().IsRegular() {
		return OnboardingInitAction{Path: display, Action: "skip_conflict", Tracked: false, Reason: "путь занят не обычным файлом"}, nil
	} else if existing, err = os.ReadFile(fullPath); err != nil {
		return OnboardingInitAction{}, err
	}

	var blockBuf strings.Builder
	blockBuf.WriteString(onboardingShadowBegin + "\n")
	for _, entry := range onboardingShadowExcludeEntries {
		blockBuf.WriteString(entry + "\n")
	}
	blockBuf.WriteString(onboardingShadowEnd)
	block := blockBuf.String()

	updated := mergeMarkedBlock(string(existing), existed, onboardingShadowBegin, onboardingShadowEnd, block)
	if existed && updated == string(existing) {
		return OnboardingInitAction{Path: display, Action: "unchanged", Tracked: false}, nil
	}
	action := "merge"
	if !existed {
		action = "create"
	}
	if !dryRun {
		if err := atomicWriteOnboardingFile(fullPath, []byte(updated), 0o644); err != nil {
			return OnboardingInitAction{}, err
		}
	}
	return OnboardingInitAction{Path: display, Action: action, Tracked: false, Preview: truncateOnboardingPreview(block + "\n")}, nil
}

func planOrMergeGitignoreFile(root string, dryRun bool) (OnboardingInitAction, error) {
	full, err := ensureSafeOnboardingPath(root, ".gitignore")
	if err != nil {
		return OnboardingInitAction{}, err
	}
	info, err := os.Lstat(full)
	existed := true
	var existing []byte
	if errors.Is(err, os.ErrNotExist) {
		existed = false
	} else if err != nil {
		return OnboardingInitAction{}, err
	} else if !info.Mode().IsRegular() {
		return OnboardingInitAction{Path: ".gitignore", Action: "skip_conflict", Tracked: true, Reason: "путь занят не обычным файлом"}, nil
	} else if existing, err = os.ReadFile(full); err != nil {
		return OnboardingInitAction{}, err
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
	for _, r := range []string{".ctx/", ".vrn-agent/", ".worktrees/"} {
		if !present[r] {
			missing = append(missing, r)
		}
	}
	if len(missing) == 0 {
		return OnboardingInitAction{Path: ".gitignore", Action: "unchanged", Tracked: true}, nil
	}

	var buf bytes.Buffer
	buf.Write(existing)
	if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n")) {
		buf.WriteByte('\n')
	}
	var added strings.Builder
	if !hasHeader {
		if len(existing) > 0 && !bytes.HasSuffix(existing, []byte("\n\n")) {
			buf.WriteByte('\n')
		}
		buf.WriteString(header + "\n")
		added.WriteString(header + "\n")
	}
	for _, line := range missing {
		buf.WriteString(line + "\n")
		added.WriteString(line + "\n")
	}
	action := "merge"
	if !existed {
		action = "create"
	}
	if !dryRun {
		if err := atomicWriteOnboardingFile(full, buf.Bytes(), 0o644); err != nil {
			return OnboardingInitAction{}, err
		}
	}
	return OnboardingInitAction{Path: ".gitignore", Action: action, Tracked: true, Preview: truncateOnboardingPreview(added.String())}, nil
}

func planOrMergeOnboardingGitHook(hooksDir, hookName, event string, dryRun bool) (OnboardingInitAction, error) {
	display := ".git/hooks/" + hookName
	full, err := ensureSafeOnboardingPath(hooksDir, hookName)
	if err != nil {
		return OnboardingInitAction{}, err
	}
	block := onboardingManagedGitHookBlock(event)

	info, err := os.Lstat(full)
	existed := true
	var existing []byte
	var mode os.FileMode
	if errors.Is(err, os.ErrNotExist) {
		existed = false
	} else if err != nil {
		return OnboardingInitAction{}, err
	} else if !info.Mode().IsRegular() {
		return OnboardingInitAction{Path: display, Action: "skip_conflict", Tracked: false, Reason: "путь занят не обычным файлом"}, nil
	} else {
		mode = info.Mode()
		if existing, err = os.ReadFile(full); err != nil {
			return OnboardingInitAction{}, err
		}
	}

	var updated string
	if !existed {
		updated = "#!/bin/sh\n" + block + "\n"
	} else {
		updated = string(existing)
		if event == "pre_push" && isPOSIXShellHook(updated) && hasForeignGitHookCode(updated) {
			updated = mergeGitHookPreamble(updated, onboardingPrePushStdinBlock)
		}
		updated = mergeMarkedBlock(updated, true, onboardingGitHookBegin, onboardingGitHookEnd, block)
		if updated == string(existing) && mode&0o111 != 0 {
			return OnboardingInitAction{Path: display, Action: "unchanged", Tracked: false}, nil
		}
	}
	action := "merge"
	if !existed {
		action = "create"
	}
	if !dryRun {
		if err := atomicWriteOnboardingFile(full, []byte(updated), 0o755); err != nil {
			return OnboardingInitAction{}, err
		}
	}
	return OnboardingInitAction{Path: display, Action: action, Tracked: false, Preview: truncateOnboardingPreview(block + "\n")}, nil
}

func onboardingManagedGitHookBlock(event string) string {
	if event != "pre_push" {
		return fmt.Sprintf("%s\nif command -v vrn >/dev/null 2>&1; then\n  vrn hook --harness git --event %s || exit $?\nelif [ -x ./bin/vrn ]; then\n  ./bin/vrn hook --harness git --event %s || exit $?\nfi\n%s",
			onboardingGitHookBegin, event, event, onboardingGitHookEnd)
	}
	return onboardingGitHookBegin +
		"\n_vrn_hook_cmd=\"\"\nif command -v vrn >/dev/null 2>&1; then\n  _vrn_hook_cmd=\"vrn\"\nelif [ -x ./bin/vrn ]; then\n  _vrn_hook_cmd=\"./bin/vrn\"\nfi\n" +
		"if [ -n \"$_vrn_hook_cmd\" ]; then\n  if [ -n \"${_vrn_pre_push_stdin:-}\" ] && [ -r \"$_vrn_pre_push_stdin\" ]; then\n" +
		"    \"$_vrn_hook_cmd\" hook --harness git --event pre_push < \"$_vrn_pre_push_stdin\" || exit $?\n  else\n" +
		"    \"$_vrn_hook_cmd\" hook --harness git --event pre_push || exit $?\n  fi\nfi\n" + onboardingGitHookEnd
}

func isPOSIXShellHook(content string) bool {
	if !strings.HasPrefix(content, "#!") {
		return true
	}
	line, _, _ := strings.Cut(content[2:], "\n")
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return false
	}
	return fields[0] == "/bin/sh" || fields[0] == "/bin/bash" ||
		(fields[0] == "/usr/bin/env" && len(fields) >= 2 && (fields[1] == "sh" || fields[1] == "bash"))
}

func hasForeignGitHookCode(orig string) bool {
	s := stripMarkedBlock(stripMarkedBlock(orig, onboardingGitHookBegin, onboardingGitHookEnd), onboardingPrePushStdinBegin, onboardingPrePushStdinEnd)
	for line := range strings.SplitSeq(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			return true
		}
	}
	return false
}

func mergeGitHookPreamble(orig, block string) string {
	if beginIdx, endIdx, ok := findMarkedBlock(orig, onboardingPrePushStdinBegin, onboardingPrePushStdinEnd); ok {
		return orig[:beginIdx] + block + orig[endIdx:]
	}
	if strings.HasPrefix(orig, "#!") {
		if nl := strings.IndexByte(orig, '\n'); nl >= 0 {
			return orig[:nl+1] + block + "\n" + orig[nl+1:]
		}
		return orig + "\n" + block + "\n"
	}
	return block + "\n" + orig
}

func stripMarkedBlock(s, beginMarker, endMarker string) string {
	for beginIdx, endIdx, ok := findMarkedBlock(s, beginMarker, endMarker); ok; beginIdx, endIdx, ok = findMarkedBlock(s, beginMarker, endMarker) {
		s = s[:beginIdx] + s[endIdx:]
	}
	return s
}

func findMarkedBlock(s, beginMarker, endMarker string) (int, int, bool) {
	beginIdx := strings.Index(s, beginMarker)
	if beginIdx < 0 {
		return 0, 0, false
	}
	afterBegin := beginIdx + len(beginMarker)
	if relEnd := strings.Index(s[afterBegin:], endMarker); relEnd >= 0 {
		return beginIdx, afterBegin + relEnd + len(endMarker), true
	}
	return 0, 0, false
}

func mergeMarkedBlock(orig string, existed bool, beginMarker, endMarker, block string) string {
	if !existed {
		return block + "\n"
	}
	if beginIdx, endIdx, ok := findMarkedBlock(orig, beginMarker, endMarker); ok {
		return orig[:beginIdx] + block + orig[endIdx:]
	}
	updated := orig
	if len(updated) > 0 && !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}
	if len(updated) > 0 && !strings.HasSuffix(updated, "\n\n") {
		updated += "\n"
	}
	return updated + block + "\n"
}
