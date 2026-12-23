package onboarding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/renameio/v2"

	"vernier/internal/coordinator"
)

type onboardingDismissDoc struct {
	Dismissed bool   `json:"dismissed"`
	UpdatedAt string `json:"updated_at"`
}

func defaultOnboardingProbeVersion(ctx context.Context, binPath string) string {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binPath, "--version")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if len(line) > 120 {
		line = line[:120]
	}
	return line
}

func (a *Service) Status(ctx context.Context) (OnboardingStatusResponse, error) {
	homeFn, lookFn, probeFn := a.Probes.resolve()
	homeDir, _ := homeFn()
	if abs, err := filepath.Abs(homeDir); err == nil && homeDir != "" {
		homeDir = abs
		if resolved, rerr := filepath.EvalSymlinks(homeDir); rerr == nil {
			homeDir = resolved
		}
	}

	cliStatus := inspectOnboardingCLI(lookFn)
	repoStatus := a.inspectOnboardingRepo(ctx, homeDir)
	if repoStatus.IsGitRepo && hasOnboardingShadowBlock(ctx, repoStatus.RepoPath) {
		repoStatus.ShadowMode = true
		repoStatus.RecommendedMode = ModeLocalOnly
		repoStatus.ShadowKnowledgeReady = shadowKnowledgeReady(ctx, repoStatus.RepoPath)
	}
	runnersStatus := a.inspectOnboardingRunners(ctx, homeDir, repoStatus.RepoPath, lookFn, probeFn)

	detectedTools := map[string]bool{}
	for _, r := range runnersStatus.Runners {
		if r.Available {
			detectedTools[r.ID] = true
		}
	}
	skillsStatus, err := inspectOnboardingSkills(homeDir, detectedTools)
	if err != nil {
		return OnboardingStatusResponse{}, err
	}

	prepareTask := OnboardingPrepareTaskStatus{Status: "none"}
	if a.Tasks != nil {
		prepareTask = a.Tasks.Find(ctx)
	}
	controlLevel := "A0"
	if a.ControlLevel != nil {
		controlLevel = a.ControlLevel(ctx)
	}

	repoReady := repoStatus.RepoInitialized && (!repoStatus.ShadowMode || repoStatus.ShadowKnowledgeReady)
	repoStatus.NeedsOnboarding = !repoStatus.IsDemo && !repoStatus.Dismissed && !repoReady
	needsOnboarding := repoStatus.NeedsOnboarding || (!repoStatus.Dismissed && !skillsStatus.SkillsInstalled)
	ready := !repoStatus.NeedsOnboarding && skillsStatus.SkillsInstalled && !skillsStatus.SkillsDrifted

	return OnboardingStatusResponse{
		Ready:           ready,
		NeedsOnboarding: needsOnboarding,
		ControlLevel:    controlLevel,
		CLI:             cliStatus,
		Skills:          skillsStatus,
		Runners:         runnersStatus,
		Repo:            repoStatus,
		PrepareTask:     prepareTask,
	}, nil
}

func inspectOnboardingCLI(lookFn func(string) (string, error)) OnboardingCLIStatus {
	st := OnboardingCLIStatus{Platform: runtime.GOOS}
	if p, err := lookFn("vrn"); err == nil && strings.TrimSpace(p) != "" {
		if resolved, rerr := filepath.EvalSymlinks(p); rerr == nil {
			p = resolved
		}
		st.CLIInPath = true
		st.CLIPath = p
	}
	if p, err := lookFn("vrn-agent"); err == nil && strings.TrimSpace(p) != "" {
		if resolved, rerr := filepath.EvalSymlinks(p); rerr == nil {
			p = resolved
		}
		st.AgentInPath = true
		st.AgentPath = p
	}
	if !st.CLIInPath {
		if runtime.GOOS == "darwin" {
			st.InstallHint = "Install vrn into ~/.local/bin using the macOS installer button or `vrn setup --install-bin`."
		} else {
			st.InstallHint = "Run `vrn setup --install-bin` and add ~/.local/bin to your PATH."
		}
	}
	return st
}

func (a *Service) onboardingRunnersConfigPath(homeDir string) string {
	if homeDir != "" {
		return filepath.Join(homeDir, ".vernier", coordinator.RunnersConfigFilename)
	}
	return filepath.Join(a.runnerDir(), coordinator.RunnersConfigFilename)
}

func (a *Service) inspectOnboardingRunners(
	ctx context.Context,
	homeDir, repoPath string,
	lookFn func(string) (string, error),
	probeFn func(context.Context, string) string,
) OnboardingRunnersStatus {
	cfgDir := filepath.Join(homeDir, ".vernier")
	if homeDir == "" {
		cfgDir = a.runnerDir()
	}
	cfgPath := filepath.Join(cfgDir, coordinator.RunnersConfigFilename)
	_, statErr := os.Lstat(cfgPath)
	cfgExists := statErr == nil

	runnersCfg := coordinator.DefaultRunnersConfig()
	if cfgExists {
		if loaded, err := coordinator.LoadRunnersConfig(coordinator.LoadOptions{ConfigDir: cfgDir}); err == nil {
			runnersCfg = loaded
		}
	}

	detected := coordinator.DetectRunners(runnersCfg, lookFn, repoPath)
	items := make([]OnboardingRunnerItem, 0, len(detected)+1)
	seen := make(map[string]bool, len(detected)+1)
	detectedCount := 0
	recommended := ""

	for _, d := range detected {
		seen[d.ID] = true
		_, configured := runnersCfg.Profiles[d.ID]
		if d.Builtin && coordinator.IsACPProfile(d.Profile) && !d.Available && !configured && !d.Default {
			continue
		}
		ver := ""
		if d.Available && d.ResolvedPath != "" {
			ver = probeFn(ctx, d.ResolvedPath)
			detectedCount++
			if recommended == "" {
				recommended = d.ID
			}
		}
		items = append(items, OnboardingRunnerItem{
			ID: d.ID, Label: d.Label, Binary: d.Binary, Available: d.Available,
			ResolvedPath: d.ResolvedPath, Version: ver, Configured: configured,
			Default: d.Default, HookSupported: d.HookSupported, HookStatus: d.HookStatus,
		})
	}
	if !seen["gemini"] {
		resolved, err := lookFn("gemini")
		avail := err == nil && strings.TrimSpace(resolved) != ""
		ver := ""
		if avail {
			ver = probeFn(ctx, resolved)
			detectedCount++
			if recommended == "" {
				recommended = "gemini"
			}
		}
		items = append(items, OnboardingRunnerItem{
			ID: "gemini", Label: "Gemini CLI (gemini)", Binary: "gemini", Available: avail,
			ResolvedPath: resolved, Version: ver, Configured: false,
			Default: runnersCfg.DefaultProfile == "gemini", HookSupported: false, HookStatus: coordinator.HookStatusUnsupported,
		})
	}

	return OnboardingRunnersStatus{
		ConfigPath:         cfgPath,
		ConfigExists:       cfgExists,
		Configured:         cfgExists && (len(runnersCfg.Profiles) > 0 || runnersCfg.DefaultProfile != ""),
		DefaultProfile:     runnersCfg.DefaultProfile,
		DetectedCount:      detectedCount,
		RecommendedProfile: recommended,
		Runners:            items,
	}
}

func (a *Service) SetupSkills(ctx context.Context, req OnboardingSetupSkillsRequest) (OnboardingSetupSkillsResponse, error) {
	homeFn, lookFn, _ := a.Probes.resolve()
	homeDir, err := homeFn()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		return OnboardingSetupSkillsResponse{}, ValidationError("Не удалось определить домашний каталог пользователя")
	}
	if abs, err := filepath.Abs(homeDir); err == nil {
		homeDir = abs
	}
	if resolved, err := filepath.EvalSymlinks(homeDir); err == nil {
		homeDir = resolved
	}

	writtenFiles, writtenCount, driftedCount, err := syncOnboardingSkillFiles(homeDir, req.Force)
	if err != nil {
		return OnboardingSetupSkillsResponse{}, err
	}

	seedRunners := req.SeedRunners == nil || *req.SeedRunners
	runnersPath := a.onboardingRunnersConfigPath(homeDir)
	runnersAction := "skipped"
	seededProfiles := []string{}
	if seedRunners {
		var seedErr error
		runnersAction, seededProfiles, seedErr = a.seedRunnersConfig(runnersPath, req.DefaultProfile, req.OverwriteRunners, lookFn)
		if seedErr != nil {
			return OnboardingSetupSkillsResponse{}, seedErr
		}
	}

	status, err := a.Status(ctx)
	if err != nil {
		return OnboardingSetupSkillsResponse{}, err
	}
	return OnboardingSetupSkillsResponse{
		OK:             driftedCount == 0,
		Files:          writtenFiles,
		WrittenCount:   writtenCount,
		DriftedCount:   driftedCount,
		RunnersPath:    runnersPath,
		RunnersAction:  runnersAction,
		SeededProfiles: seededProfiles,
		Status:         status,
	}, nil
}

func (a *Service) seedRunnersConfig(
	runnersPath, preferredDefault string,
	overwrite bool,
	lookFn func(string) (string, error),
) (string, []string, error) {
	cfgDir := filepath.Dir(runnersPath)
	_, statErr := os.Lstat(runnersPath)
	existed := statErr == nil

	cfg := coordinator.DefaultRunnersConfig()
	if existed {
		loaded, err := coordinator.LoadRunnersConfig(coordinator.LoadOptions{ConfigDir: cfgDir})
		if err != nil {
			return "", nil, ValidationError(fmt.Sprintf("Не удалось прочитать %s: %v", runnersPath, err))
		}
		cfg = loaded
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]coordinator.RunnerProfile{}
	}

	builtins := coordinator.BuiltinPresets()
	builtins["gemini"] = coordinator.RunnerProfile{
		Label: "Gemini CLI (gemini)", Binary: "gemini",
		Parser: coordinator.ParserText, PromptMode: coordinator.PromptModeStdin,
		EnvAllow: coordinator.DefaultEnvAllow(),
	}

	seedOrder := []string{
		"codex", "claude", "agy", "gemini",
		"agy-acp", "gemini-acp", "claude-acp", "codex-acp", "opencode-acp",
	}
	seeded := make([]string, 0, len(seedOrder))
	firstDetected := ""
	changed := !existed
	for _, id := range seedOrder {
		prof, ok := builtins[id]
		if !ok {
			continue
		}
		if _, err := lookFn(prof.Binary); err != nil {
			continue
		}
		if firstDetected == "" {
			firstDetected = id
		}
		if _, exists := cfg.Profiles[id]; !exists || overwrite {
			cfg.Profiles[id] = prof
			seeded = append(seeded, id)
			changed = true
		}
	}

	pref := strings.TrimSpace(preferredDefault)
	if pref != "" {
		merged := coordinator.MergeProfiles(cfg)
		if _, ok := merged[pref]; !ok {
			if _, okBuiltin := builtins[pref]; !okBuiltin {
				return "", nil, ValidationError(fmt.Sprintf("Неизвестный профиль раннера %q", pref))
			}
		}
		if cfg.DefaultProfile != pref {
			cfg.DefaultProfile = pref
			changed = true
		}
	} else if cfg.DefaultProfile == "" && firstDetected != "" {
		cfg.DefaultProfile = firstDetected
		changed = true
	}

	if !changed {
		return "unchanged", seeded, nil
	}
	if err := coordinator.SaveRunnersConfig(runnersPath, cfg); err != nil {
		return "", nil, err
	}
	if a.Runners != nil {
		a.Runners.Reload()
	}
	if !existed {
		return "created", seeded, nil
	}
	return "merged", seeded, nil
}

func (a *Service) Dismiss(ctx context.Context, dismissed bool) (OnboardingDismissResponse, error) {
	homeFn, _, _ := a.Probes.resolve()
	homeDir, err := homeFn()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		return OnboardingDismissResponse{}, ValidationError("Не удалось определить домашний каталог пользователя")
	}
	repoPath, _ := a.RepoPath, a.Demo
	slug := onboardingRepoSlug(repoPath, a.Project)
	path, err := ensureSafeOnboardingPath(homeDir, filepath.Join(".vernier", "repos", slug, "onboarding.json"))
	if err != nil {
		return OnboardingDismissResponse{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return OnboardingDismissResponse{}, err
	}
	raw, err := json.MarshalIndent(onboardingDismissDoc{
		Dismissed: dismissed,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return OnboardingDismissResponse{}, err
	}
	if err := renameio.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		return OnboardingDismissResponse{}, err
	}
	status, err := a.Status(ctx)
	if err != nil {
		return OnboardingDismissResponse{}, err
	}
	return OnboardingDismissResponse{OK: true, Dismissed: dismissed, Status: status}, nil
}

func readOnboardingDismissed(homeDir, repoPath, projectKey string) bool {
	if strings.TrimSpace(homeDir) == "" {
		return false
	}
	slug := onboardingRepoSlug(repoPath, projectKey)
	path := filepath.Join(homeDir, ".vernier", "repos", slug, "onboarding.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var doc onboardingDismissDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false
	}
	return doc.Dismissed
}

func onboardingRepoSlug(repoPath, projectKey string) string {
	key := strings.TrimSpace(repoPath)
	if key == "" {
		key = strings.TrimSpace(projectKey)
	}
	if key == "" {
		return "default"
	}
	sum := sha256.Sum256([]byte(key))
	base := strings.ToLower(filepath.Base(key))
	var b strings.Builder
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	prefix := b.String()
	if prefix == "" {
		prefix = "repo"
	}
	if len(prefix) > 24 {
		prefix = prefix[:24]
	}
	return prefix + "-" + hex.EncodeToString(sum[:6])
}

func ensureSafeOnboardingPath(baseDir, relPath string) (string, error) {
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
	for part := range strings.SplitSeq(cleanRel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", fmt.Errorf("выход за пределы каталога запрещён: %s", relPath)
		}
		cur = filepath.Join(cur, part)
		if info, lerr := os.Lstat(cur); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("символическая ссылка запрещена: %s", relPath)
		}
	}
	relCheck, err := filepath.Rel(absBase, cur)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("путь выходит за пределы каталога: %s", relPath)
	}
	return cur, nil
}

func atomicWriteOnboardingFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return renameio.WriteFile(path, data, perm)
}

func onboardingSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
