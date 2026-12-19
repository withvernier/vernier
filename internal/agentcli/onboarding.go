package agentcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"vernier/internal/codexrules"
	"vernier/internal/openspec"
	"vernier/skills"
)

const (
	OnboardingModeLocalOnly = "local_only"
	OnboardingModeTracked   = "tracked"

	defaultOnboardingADRReadme = "# Architectural Decision Records (ADR)\n\n" +
		"Record key architectural boundaries, invariants, and trade-offs here as `ADR-NNNN-<slug>.md`.\n"
)

// OnboardingCLIInfo reports whether vrn and vrn-agent are available on PATH.
type OnboardingCLIInfo struct {
	CLIInPath   bool   `json:"cli_in_path"`
	CLIPath     string `json:"cli_path,omitempty"`
	AgentInPath bool   `json:"agent_in_path"`
	AgentPath   string `json:"agent_path,omitempty"`
	InstallHint string `json:"install_hint,omitempty"`
	Platform    string `json:"platform"`
}

// OnboardingRunnerProbe reports local availability and version for one AI CLI runner.
type OnboardingRunnerProbe struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Binary       string `json:"binary"`
	Available    bool   `json:"available"`
	ResolvedPath string `json:"resolved_path,omitempty"`
	Version      string `json:"version,omitempty"`
}

// OnboardingSkillToolInfo summarizes embedded skill freshness for one agent tool.
type OnboardingSkillToolInfo struct {
	Tool         string `json:"tool"`
	Status       string `json:"status"` // "fresh" | "drifted" | "missing"
	Installed    bool   `json:"installed"`
	Drifted      bool   `json:"drifted"`
	ToolDetected bool   `json:"tool_detected"`
	Path         string `json:"path"`
	RulesOK      *bool  `json:"rules_ok,omitempty"`
	FilesTotal   int    `json:"files_total"`
	FilesFresh   int    `json:"files_fresh"`
	FilesDrifted int    `json:"files_drifted"`
	FilesMissing int    `json:"files_missing"`
}

// OnboardingSkillsSnapshot summarizes installed skill status across supported agent tools.
type OnboardingSkillsSnapshot struct {
	Status          string                    `json:"status"` // "fresh" | "drifted" | "missing"
	SkillsInstalled bool                      `json:"skills_installed"`
	SkillsDrifted   bool                      `json:"skills_drifted"`
	EmbeddedSHA256  string                    `json:"embedded_sha256,omitempty"`
	Tools           []OnboardingSkillToolInfo `json:"tools"`
}

// OnboardingInitResult reports planned or executed repository initialization actions.
type OnboardingInitResult struct {
	OK                bool                                 `json:"ok"`
	Mode              string                               `json:"mode"`
	DryRun            bool                                 `json:"dry_run"`
	Root              string                               `json:"root"`
	IsGitRepo         bool                                 `json:"is_git_repo"`
	GitignoreImpact   string                               `json:"gitignore_impact"`
	ExcludedPaths     []string                             `json:"excluded_paths"`
	DetectedLanguages []string                             `json:"detected_languages"`
	Components        []openspec.BootstrapComponentSummary `json:"components"`
	Actions           []initAction                         `json:"actions"`
}

// InspectOnboardingCLI checks vrn and vrn-agent binary availability on PATH without writing to disk.
func InspectOnboardingCLI(lookPath func(string) (string, error)) OnboardingCLIInfo {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	info := OnboardingCLIInfo{Platform: runtime.GOOS}
	if p, err := lookPath("vrn"); err == nil && strings.TrimSpace(p) != "" {
		if resolved, rerr := filepath.EvalSymlinks(p); rerr == nil {
			p = resolved
		}
		info.CLIInPath = true
		info.CLIPath = p
	}
	if p, err := lookPath("vrn-agent"); err == nil && strings.TrimSpace(p) != "" {
		if resolved, rerr := filepath.EvalSymlinks(p); rerr == nil {
			p = resolved
		}
		info.AgentInPath = true
		info.AgentPath = p
	}
	if !info.CLIInPath {
		info.InstallHint = "Install vrn into ~/.local/bin via `vrn setup --install-bin` and ensure ~/.local/bin is in PATH."
	}
	return info
}

// DetectOnboardingRunners probes codex, claude, agy, and gemini binaries on PATH without writing to disk.
func DetectOnboardingRunners(ctx context.Context, lookPath func(string) (string, error), probeVersion func(context.Context, string) string) []OnboardingRunnerProbe {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if probeVersion == nil {
		probeVersion = defaultProbeBinaryVersion
	}
	specs := []struct {
		id     string
		label  string
		binary string
	}{
		{id: "codex", label: "Codex CLI (codex)", binary: "codex"},
		{id: "claude", label: "Claude Code (claude)", binary: "claude"},
		{id: "agy", label: "Antigravity (agy)", binary: "agy"},
		{id: "gemini", label: "Gemini CLI (gemini)", binary: "gemini"},
	}
	out := make([]OnboardingRunnerProbe, 0, len(specs))
	for _, s := range specs {
		item := OnboardingRunnerProbe{ID: s.id, Label: s.label, Binary: s.binary}
		if resolved, err := lookPath(s.binary); err == nil && strings.TrimSpace(resolved) != "" {
			item.Available = true
			item.ResolvedPath = resolved
			item.Version = probeVersion(ctx, resolved)
		}
		out = append(out, item)
	}
	return out
}

func defaultProbeBinaryVersion(ctx context.Context, binPath string) string {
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

func loadAllOnboardingSkillTargets(home string) ([]setupTarget, error) {
	base, err := loadSetupTargets(home)
	if err != nil {
		return nil, err
	}
	absHome := home
	if abs, err := filepath.Abs(home); err == nil {
		absHome = abs
	}
	if resolved, err := filepath.EvalSymlinks(absHome); err == nil {
		absHome = resolved
	}
	relFiles, err := skills.ListSkillFiles()
	if err != nil {
		return nil, err
	}
	for _, rel := range relFiles {
		if !includeAgySkillAsset(rel) {
			continue
		}
		raw, rerr := skills.ReadFile("vernier/" + rel)
		if rerr != nil {
			return nil, rerr
		}
		relPath := ".claude/skills/vernier/" + rel
		full, serr := ensureSafePath(absHome, relPath)
		if serr != nil {
			return nil, serr
		}
		base = append(base, setupTarget{
			Env:      "claude",
			Kind:     skillAssetKind(rel),
			RelPath:  relPath,
			FullPath: full,
			Content:  raw,
		})
	}
	return base, nil
}

// InspectOnboardingSkills performs a strictly read-only inspection of installed Vernier skills.
func InspectOnboardingSkills(home string, detectedTools map[string]bool) (OnboardingSkillsSnapshot, error) {
	sha, _ := skills.SkillSHA256()
	snap := OnboardingSkillsSnapshot{
		Status:         "missing",
		EmbeddedSHA256: sha,
		Tools:          make([]OnboardingSkillToolInfo, 0, 3),
	}
	if strings.TrimSpace(home) == "" {
		return snap, nil
	}
	targets, err := loadAllOnboardingSkillTargets(home)
	if err != nil {
		return snap, err
	}
	toolDirs := map[string]string{
		"codex":  filepath.Join(home, ".codex", "skills", "vernier"),
		"claude": filepath.Join(home, ".claude", "skills", "vernier"),
		"agy":    filepath.Join(home, ".gemini", "skills", "vernier"),
	}
	toolDirs["agy"] = filepath.Join(home, ".gemini", "config", "skills", "vernier")

	byTool := make(map[string]*OnboardingSkillToolInfo, 3)
	for _, name := range []string{"codex", "claude", "agy"} {
		byTool[name] = &OnboardingSkillToolInfo{
			Tool:         name,
			Status:       "missing",
			ToolDetected: detectedTools[name],
			Path:         toolDirs[name],
		}
	}
	for _, t := range targets {
		info := byTool[t.Env]
		if info == nil {
			continue
		}
		inspectOneSkillTarget(info, t)
	}

	coreInstalled := true
	anyDrifted := false
	for _, name := range []string{"codex", "claude", "agy"} {
		info := byTool[name]
		finalizeSkillToolStatus(info)
		snap.Tools = append(snap.Tools, *info)
		required := name == "codex" || name == "agy" || info.ToolDetected || info.Installed
		if required && !info.Installed {
			coreInstalled = false
		}
		if required && info.Drifted {
			anyDrifted = true
		}
	}
	snap.SkillsInstalled = coreInstalled
	snap.SkillsDrifted = anyDrifted
	switch {
	case !coreInstalled:
		snap.Status = "missing"
	case anyDrifted:
		snap.Status = "drifted"
	default:
		snap.Status = "fresh"
	}
	return snap, nil
}

func inspectOneSkillTarget(info *OnboardingSkillToolInfo, t setupTarget) {
	info.FilesTotal++
	expectedSHA := sha256Hex(t.Content)
	st, err := os.Lstat(t.FullPath)
	if errors.Is(err, os.ErrNotExist) {
		info.FilesMissing++
		if t.IsRules {
			v := false
			info.RulesOK = &v
		}
		return
	}
	if err != nil || !st.Mode().IsRegular() {
		info.FilesDrifted++
		if t.IsRules {
			v := false
			info.RulesOK = &v
		}
		return
	}
	raw, err := os.ReadFile(t.FullPath)
	if err != nil {
		info.FilesDrifted++
		return
	}
	if t.IsRules {
		status, _, _ := codexrules.Evaluate(raw, t.Content)
		ok := status == "up_to_date" && codexRulesAllowsCtxAgent(raw) && !codexRulesAllowsBareCtx(raw)
		info.RulesOK = &ok
		if ok {
			info.FilesFresh++
		} else {
			info.FilesDrifted++
		}
		return
	}
	if sha256Hex(raw) == expectedSHA {
		info.FilesFresh++
	} else {
		info.FilesDrifted++
	}
}

func finalizeSkillToolStatus(info *OnboardingSkillToolInfo) {
	if info.FilesTotal == 0 {
		info.Status = "missing"
		return
	}
	if info.FilesFresh == info.FilesTotal && info.FilesDrifted == 0 && info.FilesMissing == 0 {
		info.Installed = true
		info.Drifted = false
		info.Status = "fresh"
		return
	}
	if info.FilesMissing == info.FilesTotal {
		info.Installed = false
		info.Drifted = false
		info.Status = "missing"
		return
	}
	info.Installed = info.FilesFresh > 0 || info.FilesDrifted > 0
	info.Drifted = true
	info.Status = "drifted"
}

// RunOnboardingSetupSkills installs or updates embedded skills for agy, codex, and claude.
func RunOnboardingSetupSkills(home string, force bool) (object, error) {
	absHome, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(absHome); err == nil {
		absHome = resolved
	}
	targets, err := loadAllOnboardingSkillTargets(absHome)
	if err != nil {
		return nil, err
	}
	return runSetupWithTargets(absHome, targets, false, force, false, false)
}

// RunOnboardingInit previews or applies local_only (shadow .git/info/exclude) or tracked repo initialization.
func RunOnboardingInit(ctx context.Context, startDir, mode string, dryRun, gitHooks bool) (OnboardingInitResult, error) {
	normMode := strings.ToLower(strings.TrimSpace(mode))
	if normMode == "" {
		normMode = OnboardingModeLocalOnly
	}
	if normMode != OnboardingModeLocalOnly && normMode != OnboardingModeTracked {
		return OnboardingInitResult{}, fmt.Errorf("unsupported onboarding init mode %q (expected %q or %q)", mode, OnboardingModeLocalOnly, OnboardingModeTracked)
	}
	root, inGit, err := resolveRepoRoot(ctx, startDir)
	if err != nil {
		return OnboardingInitResult{}, err
	}
	if normMode == OnboardingModeLocalOnly && !inGit {
		return OnboardingInitResult{}, errors.New("режим local_only требует Git-репозиторий (.git/info/exclude)")
	}

	opts := InitOptions{
		DryRun:   dryRun,
		Shadow:   normMode == OnboardingModeLocalOnly,
		GitHooks: gitHooks && inGit,
	}
	rawRes, err := RunInit(ctx, root, opts)
	if err != nil {
		return OnboardingInitResult{}, err
	}
	actions, _ := rawRes["actions"].([]initAction)

	res := OnboardingInitResult{
		OK:                true,
		Mode:              normMode,
		DryRun:            dryRun,
		Root:              root,
		IsGitRepo:         inGit,
		GitignoreImpact:   "none",
		ExcludedPaths:     []string{},
		DetectedLanguages: []string{},
		Components:        []openspec.BootstrapComponentSummary{},
		Actions:           slices.Clone(actions),
	}
	if normMode == OnboardingModeLocalOnly {
		res.ExcludedPaths = slices.Clone(shadowExcludeEntries)
	} else {
		for _, act := range actions {
			if act.Path == ".gitignore" {
				res.GitignoreImpact = act.Action
				break
			}
		}
		adrAct, adrErr := planOrCreateFile(root, "docs/adr/README.md", []byte(defaultOnboardingADRReadme), dryRun)
		if adrErr != nil {
			return OnboardingInitResult{}, adrErr
		}
		res.Actions = append(res.Actions, adrAct)
	}

	if boot, berr := openspec.BootstrapArchitecture(root, openspec.BootstrapOptions{}); berr == nil {
		res.DetectedLanguages = slices.Clone(boot.Stack.Languages)
		res.Components = slices.Clone(boot.Components)
	}
	return res, nil
}
