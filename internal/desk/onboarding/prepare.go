package onboarding

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"vernier/internal/openspec"
)

func (a *Service) PrepareProject(ctx context.Context, req OnboardingPrepareProjectRequest) (OnboardingPrepareProjectResponse, error) {
	if !a.Demo && a.RepoPath != "" {
		shadow, err := hasPrepareShadowBlock(ctx, a.RepoPath)
		if err != nil {
			return OnboardingPrepareProjectResponse{}, err
		}
		if shadow {
			return a.prepareShadowProject(ctx)
		}
	}
	if a.Tasks == nil {
		return OnboardingPrepareProjectResponse{}, ValidationError("База данных Desk недоступна")
	}
	parts := defaultOnboardingPrepareParts(a.Project != "")
	existing := a.Tasks.Find(ctx)
	if existing.Exists {
		st, err := a.Status(ctx)
		if err != nil {
			return OnboardingPrepareProjectResponse{}, err
		}
		return OnboardingPrepareProjectResponse{
			Created: false,
			TaskID:  existing.TaskID,
			TaskKey: existing.TaskKey,
			Title:   existing.Title,
			Status:  existing.Status,
			Parts:   parts,
			State:   st,
		}, nil
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = PrepareDefaultTitle
	}
	if len([]rune(title)) > 160 {
		title = string([]rune(title)[:160])
	}

	body := PrepareMarker + "\n\n" +
		"Стартовый аудит репозитория для безопасной работы с Vernier:\n" +
		"- R1: Проверить и уточнить C4-компоненты и связи в openspec/architecture.yaml.\n" +
		"- R2: Зафиксировать стартовые архитектурные решения (ADR) в docs/adr/.\n" +
		"- R3: Описать ключевые поведенческие контракты в openspec/specs/."
	taskID, err := a.Tasks.Create(ctx, title, body, parts)
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}
	found := a.Tasks.Find(ctx)
	taskKey := found.TaskKey
	if taskKey == "" {
		taskKey = taskID
	}
	st, err := a.Status(ctx)
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}
	return OnboardingPrepareProjectResponse{
		Created: true,
		TaskID:  taskID,
		TaskKey: taskKey,
		Title:   title,
		Status:  "open",
		Parts:   parts,
		State:   st,
	}, nil
}

// Only a complete managed block opts a repository into local preparation.
// A team .gitignore or a recommended initialization mode is not an opt-in.
func hasPrepareShadowBlock(ctx context.Context, root string) (bool, error) {
	if !isGitRepoDir(ctx, root) {
		return false, ctx.Err()
	}
	path, err := resolveOnboardingGitExclude(ctx, root)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, ValidationError("Expected a regular file at .git/info/exclude")
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	started := false
	for s.Scan() {
		switch strings.TrimSpace(s.Text()) {
		case onboardingShadowBegin:
			started = true
		case onboardingShadowEnd:
			if started {
				return true, nil
			}
		}
	}
	return false, s.Err()
}

// Recompute the checklist on every call. Local files can change without a new
// HEAD, so neither a previous Git task nor its completion proves readiness.
func (a *Service) prepareShadowProject(ctx context.Context) (OnboardingPrepareProjectResponse, error) {
	// A tracked task may predate the change of mode. Keep it out of this
	// snapshot without changing the shared service or the task itself.
	local := *a
	local.Tasks = nil
	st, err := local.Status(ctx)
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}
	parts, err := shadowPreparationChecks(ctx, a.RepoPath)
	if err != nil {
		return OnboardingPrepareProjectResponse{}, err
	}
	status := "shadow_pending"
	if len(parts) == 0 {
		status = "done"
	}
	return OnboardingPrepareProjectResponse{
		Title:  "Verify local shadow files",
		Status: status,
		Parts:  parts,
		State:  st,
	}, nil
}

func shadowPreparationChecks(ctx context.Context, root string) ([]OnboardingPreparePart, error) {
	parts := []OnboardingPreparePart{}
	add := func(key, text string) {
		parts = append(parts, OnboardingPreparePart{Key: key, Text: text, Paths: []string{}})
	}
	// Some local_only blocks omit docs/adr/. Check the effective rules
	// before suggesting local edits, without rewriting the operator's exclusions.
	out, err := onboardingGitCommand(ctx, root, "check-ignore", "--", "openspec/", "docs/adr/").Output()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return nil, fmt.Errorf("check shadow exclusions: %w", err)
	}
	if string(out) != "openspec/\ndocs/adr/\n" {
		add("exclude", "Before editing, exclude openspec/ and docs/adr/ in .git/info/exclude and retry preparation.")
		return parts, nil
	}

	catalog, err := openspec.Load(root)
	if err != nil || len(catalog.Specs) == 0 || !shadowPreparationSpecsOK(ctx, root, catalog) {
		add("spec", "Verify the local C4 map in openspec/architecture.yaml and the contracts in openspec/specs/ with vrn agent spec validate.")
	}
	if _, adrErr := openspec.ValidateAcceptedADRPaths(root, catalog.ADRs); adrErr != nil || len(catalog.ADRs) == 0 {
		add("adr", "Check that docs/adr/ contains at least one valid local architecture decision record.")
	}
	if err != nil || !shadowPreparationRelationsOK(root, catalog.Architecture) {
		add("architecture", "Check local C4 relations with vrn agent arch check -reflexion -strict and retry preparation.")
	}
	return parts, ctx.Err()
}

// Match spec validate, including invariant bindings in active changes.
func shadowPreparationSpecsOK(ctx context.Context, root string, catalog openspec.Catalog) bool {
	bundles := make([]openspec.Bundle, 0, len(catalog.Changes))
	for _, name := range catalog.Changes {
		if ctx.Err() != nil {
			return false
		}
		bundle, err := openspec.Change(root, name, "")
		if err != nil || openspec.ValidateBundleTests(root, bundle) != nil {
			return false
		}
		bundles = append(bundles, bundle)
	}
	_, err := openspec.ValidateCatalogInvariants(root, catalog, bundles)
	return err == nil
}

func shadowPreparationRelationsOK(root string, arch openspec.Architecture) bool {
	repo, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer repo.Close()
	report, err := openspec.CheckReflexionFS(repo.FS(), arch)
	return err == nil && report.OK
}

func defaultOnboardingPrepareParts(hasProjectRepo bool) []OnboardingPreparePart {
	p1 := OnboardingPreparePart{Key: "R1", Text: "R1: Сверить и уточнить карту C4-компонентов и связей в openspec/architecture.yaml"}
	p2 := OnboardingPreparePart{Key: "R2", Text: "R2: Зафиксировать стартовые ADR для ключевых архитектурных границ в docs/adr/"}
	p3 := OnboardingPreparePart{Key: "R3", Text: "R3: Описать ключевые поведенческие спецификации OpenSpec в openspec/specs/"}
	if hasProjectRepo {
		p1.Paths = []string{"openspec/architecture.yaml"}
		p2.Paths = []string{"docs/adr/"}
		p3.Paths = []string{"openspec/specs/"}
	} else {
		p1.Paths = []string{}
		p2.Paths = []string{}
		p3.Paths = []string{}
	}
	return []OnboardingPreparePart{p1, p2, p3}
}

func onboardingGitCommand(ctx context.Context, root string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = root
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
	}
	return cmd
}

func resolveOnboardingGitExclude(ctx context.Context, root string) (string, error) {
	out, err := onboardingGitCommand(ctx, root, "rev-parse", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить git-common-dir: %w", err)
	}
	commonDir := strings.TrimSpace(string(out))
	if commonDir == "" {
		return "", errors.New("пустой путь git-common-dir")
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(root, commonDir)
	}
	return ensureSafeOnboardingPath(filepath.Clean(commonDir), "info/exclude")
}

func resolveOnboardingGitHooksDir(ctx context.Context, root string) (string, error) {
	out, err := onboardingGitCommand(ctx, root, "rev-parse", "--git-path", "hooks").Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить каталог git hooks: %w", err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", errors.New("пустой путь к каталогу git hooks")
	}
	if !filepath.IsAbs(p) {
		return ensureSafeOnboardingPath(root, filepath.ToSlash(p))
	}
	cleanAbs := filepath.Clean(p)
	if info, err := os.Lstat(cleanAbs); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("символическая ссылка запрещена: %s", cleanAbs)
	}
	return cleanAbs, nil
}

func isGitRepoDir(ctx context.Context, dir string) bool {
	out, err := onboardingGitCommand(ctx, dir, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func dirOrFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func regularFileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func dirHasMarkdownOrFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			return true
		}
	}
	return false
}

func truncateOnboardingPreview(s string) string {
	const maxBytes = 2048
	const maxLines = 40
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	truncated := false
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		truncated = true
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxBytes {
		out = out[:maxBytes]
		truncated = true
	}
	if truncated {
		out += "\n... (truncated)"
	}
	return out
}
