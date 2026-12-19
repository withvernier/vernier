package agentcli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInspectOnboardingCLIAndRunnersReadOnly(t *testing.T) {
	look := func(name string) (string, error) {
		switch name {
		case "vrn":
			return "/usr/local/bin/vrn", nil
		case "codex":
			return "/opt/bin/codex", nil
		case "claude":
			return "/opt/bin/claude", nil
		default:
			return "", errors.New("not found")
		}
	}
	probe := func(_ context.Context, bin string) string {
		if strings.HasSuffix(bin, "codex") {
			return "codex 1.2.3"
		}
		if strings.HasSuffix(bin, "claude") {
			return "claude 2.0.0"
		}
		return ""
	}

	cliInfo := InspectOnboardingCLI(look)
	if !cliInfo.CLIInPath || cliInfo.CLIPath == "" || cliInfo.AgentInPath {
		t.Fatalf("unexpected CLI info: %+v", cliInfo)
	}

	missingCLI := InspectOnboardingCLI(func(string) (string, error) { return "", errors.New("missing") })
	if missingCLI.CLIInPath || missingCLI.InstallHint == "" {
		t.Fatalf("expected install hint when vrn missing, got %+v", missingCLI)
	}

	runners := DetectOnboardingRunners(t.Context(), look, probe)
	if len(runners) != 4 {
		t.Fatalf("expected 4 probed runners, got %d", len(runners))
	}
	byID := make(map[string]OnboardingRunnerProbe, len(runners))
	for _, r := range runners {
		byID[r.ID] = r
	}
	if !byID["codex"].Available || byID["codex"].Version != "codex 1.2.3" {
		t.Fatalf("unexpected codex probe: %+v", byID["codex"])
	}
	if !byID["claude"].Available || byID["claude"].Version != "claude 2.0.0" {
		t.Fatalf("unexpected claude probe: %+v", byID["claude"])
	}
	if byID["agy"].Available || byID["gemini"].Available {
		t.Fatalf("expected agy/gemini unavailable: %+v %+v", byID["agy"], byID["gemini"])
	}
}

func TestInspectAndSetupOnboardingSkillsLifecycle(t *testing.T) {
	home := t.TempDir()
	absHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		absHome = home
	}

	// 1. Fresh empty HOME: strictly read-only, reports missing, creates zero files.
	snap1, err := InspectOnboardingSkills(absHome, map[string]bool{"codex": true, "claude": true, "agy": true})
	if err != nil {
		t.Fatalf("InspectOnboardingSkills empty home: %v", err)
	}
	if snap1.Status != "missing" || snap1.SkillsInstalled || snap1.SkillsDrifted {
		t.Fatalf("expected missing status, got %+v", snap1)
	}
	entries, err := os.ReadDir(absHome)
	if err != nil || len(entries) != 0 {
		t.Fatalf("InspectOnboardingSkills must not write to HOME, got entries=%v err=%v", entries, err)
	}

	// 2. Setup skills installs agy, codex (+ rules), and claude.
	res, err := RunOnboardingSetupSkills(absHome, false)
	if err != nil {
		t.Fatalf("RunOnboardingSetupSkills failed: %v", err)
	}
	if res["ok"] != true || res["drifted"] != 0 {
		t.Fatalf("unexpected setup result: %+v", res)
	}
	snap2, err := InspectOnboardingSkills(absHome, map[string]bool{"codex": true, "claude": true, "agy": true})
	if err != nil {
		t.Fatalf("InspectOnboardingSkills after setup: %v", err)
	}
	if snap2.Status != "fresh" || !snap2.SkillsInstalled || snap2.SkillsDrifted {
		t.Fatalf("expected fresh after setup, got %+v", snap2)
	}
	for _, tool := range snap2.Tools {
		if tool.Status != "fresh" || !tool.Installed || tool.Drifted {
			t.Fatalf("expected tool %s fresh, got %+v", tool.Tool, tool)
		}
	}

	// 3. Local edit triggers drifted status, force re-sync restores fresh.
	claudeSkill := filepath.Join(absHome, ".claude", "skills", "vernier", "SKILL.md")
	if err := os.WriteFile(claudeSkill, []byte("# edited locally\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap3, err := InspectOnboardingSkills(absHome, map[string]bool{"claude": true})
	if err != nil {
		t.Fatalf("InspectOnboardingSkills after edit: %v", err)
	}
	if snap3.Status != "drifted" || !snap3.SkillsDrifted {
		t.Fatalf("expected drifted after local edit, got %+v", snap3)
	}
	if _, err := RunOnboardingSetupSkills(absHome, true); err != nil {
		t.Fatalf("force setup failed: %v", err)
	}
	snap4, err := InspectOnboardingSkills(absHome, map[string]bool{"claude": true})
	if err != nil {
		t.Fatalf("InspectOnboardingSkills after force sync: %v", err)
	}
	if snap4.Status != "fresh" || snap4.SkillsDrifted {
		t.Fatalf("expected fresh after force sync, got %+v", snap4)
	}
}

func TestRunOnboardingInitDryRunLocalOnlyAndTracked(t *testing.T) {
	// 1. Dry-run makes zero disk changes.
	repo1 := initTestGitRepoBranch(t, "main")
	if err := os.WriteFile(filepath.Join(repo1, "go.mod"), []byte("module example.com/sample\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo1, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo1, "add", "go.mod", "main.go")
	runGitCmd(t, repo1, "commit", "-m", "init sample go app")

	preview, err := RunOnboardingInit(t.Context(), repo1, OnboardingModeLocalOnly, true, false)
	if err != nil {
		t.Fatalf("dry-run local_only failed: %v", err)
	}
	if !preview.DryRun || preview.Mode != OnboardingModeLocalOnly || preview.GitignoreImpact != "none" {
		t.Fatalf("unexpected dry-run preview: %+v", preview)
	}
	if !slices.Contains(preview.ExcludedPaths, "openspec/") {
		t.Fatalf("expected openspec/ in excluded_paths, got %v", preview.ExcludedPaths)
	}
	if _, err := os.Stat(filepath.Join(repo1, "openspec")); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create openspec/, err=%v", err)
	}
	if status := strings.TrimSpace(runGitCmd(t, repo1, "status", "--short")); status != "" {
		t.Fatalf("dry-run dirtied repo: %s", status)
	}

	// 2. Apply local_only: creates files locally and excludes them via .git/info/exclude so git status stays clean.
	appliedLocal, err := RunOnboardingInit(t.Context(), repo1, OnboardingModeLocalOnly, false, false)
	if err != nil {
		t.Fatalf("apply local_only failed: %v", err)
	}
	if appliedLocal.DryRun || appliedLocal.GitignoreImpact != "none" {
		t.Fatalf("unexpected applied local_only result: %+v", appliedLocal)
	}
	if _, err := os.Stat(filepath.Join(repo1, "openspec", "architecture.yaml")); err != nil {
		t.Fatalf("expected openspec/architecture.yaml created: %v", err)
	}
	if status := strings.TrimSpace(runGitCmd(t, repo1, "status", "--short")); status != "" {
		t.Fatalf("expected 100%% clean git status in local_only mode, got:\n%s", status)
	}

	// 3. Apply tracked in fresh repo: creates openspec/, docs/adr/README.md, and .gitignore.
	repo2 := initTestGitRepoBranch(t, "main")
	appliedTracked, err := RunOnboardingInit(t.Context(), repo2, OnboardingModeTracked, false, false)
	if err != nil {
		t.Fatalf("apply tracked failed: %v", err)
	}
	if appliedTracked.Mode != OnboardingModeTracked || appliedTracked.GitignoreImpact == "none" {
		t.Fatalf("unexpected tracked result: %+v", appliedTracked)
	}
	for _, rel := range []string{"openspec/config.yaml", "openspec/architecture.yaml", "docs/adr/README.md", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(repo2, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("expected tracked file %s: %v", rel, err)
		}
	}
}
