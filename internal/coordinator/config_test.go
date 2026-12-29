package coordinator

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makePrivateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeFileMode(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestConfigRejectsUnknownKeys(t *testing.T) {
	t.Parallel()
	dir := makePrivateDir(t)
	coordPath := filepath.Join(dir, CoordinatorConfigFilename)
	writeFileMode(t, coordPath, "mode: suggest\nunknown_setting: true\n", 0o600)

	if _, err := LoadCoordinatorConfig(LoadOptions{ConfigDir: dir}); err == nil {
		t.Fatal("expected unknown YAML key in coordinator.yaml to be rejected")
	}

	runnersPath := filepath.Join(dir, RunnersConfigFilename)
	writeFileMode(t, runnersPath, "default_profile: codex\nprofiles:\n  codex:\n    binary: codex\n    bogus_field: 1\n", 0o600)
	if _, err := LoadRunnersConfig(LoadOptions{ConfigDir: dir}); err == nil {
		t.Fatal("expected unknown nested YAML key in runners.yaml to be rejected")
	}
}

func TestConfigRejectsInsecurePermissionsAndSymlinks(t *testing.T) {
	t.Parallel()

	t.Run("rejects_0644_permissions", func(t *testing.T) {
		dir := makePrivateDir(t)
		coordPath := filepath.Join(dir, CoordinatorConfigFilename)
		writeFileMode(t, coordPath, "mode: suggest\n", 0o644)

		_, err := LoadCoordinatorConfig(LoadOptions{ConfigDir: dir})
		if !errors.Is(err, ErrInsecureConfigPath) {
			t.Fatalf("expected ErrInsecureConfigPath for 0644 file, got: %v", err)
		}
	})

	t.Run("rejects_0640_and_0400_permissions", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o640, 0o400, 0o660} {
			dir := makePrivateDir(t)
			runnersPath := filepath.Join(dir, RunnersConfigFilename)
			writeFileMode(t, runnersPath, "default_profile: claude\n", mode)
			_, err := LoadRunnersConfig(LoadOptions{ConfigDir: dir})
			if !errors.Is(err, ErrInsecureConfigPath) {
				t.Fatalf("mode %04o: expected ErrInsecureConfigPath, got: %v", mode, err)
			}
		}
	})

	t.Run("rejects_symlink", func(t *testing.T) {
		dir := makePrivateDir(t)
		target := filepath.Join(dir, "real.yaml")
		writeFileMode(t, target, "mode: suggest\n", 0o600)
		link := filepath.Join(dir, CoordinatorConfigFilename)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		_, err := LoadCoordinatorConfig(LoadOptions{ConfigDir: dir})
		if !errors.Is(err, ErrInsecureConfigPath) {
			t.Fatalf("expected ErrInsecureConfigPath for symlink, got: %v", err)
		}
		if err := SaveCoordinatorConfig(link, DefaultCoordinatorConfig()); !errors.Is(err, ErrInsecureConfigPath) {
			t.Fatalf("expected SaveCoordinatorConfig to refuse symlink, got: %v", err)
		}
	})
}

func TestConfigPreservesKeyCasing(t *testing.T) {
	t.Parallel()
	dir := makePrivateDir(t)
	runnersPath := filepath.Join(dir, RunnersConfigFilename)
	writeFileMode(t, runnersPath, `default_profile: MyCustomClaude
profiles:
  MyCustomClaude:
    label: "Custom Claude"
    binary: claude
    parser: claude_jsonl
    env:
      ANTHROPIC_BASE_URL: "https://internal.example"
      MixedCaseFlag: "YesValue"
`, 0o600)

	cfg, err := LoadRunnersConfig(LoadOptions{ConfigDir: dir})
	if err != nil {
		t.Fatalf("LoadRunnersConfig: %v", err)
	}
	prof, ok := cfg.Profiles["MyCustomClaude"]
	if !ok {
		t.Fatalf("expected case-preserved profile key MyCustomClaude, got keys=%v", cfg.Profiles)
	}
	if prof.Env["ANTHROPIC_BASE_URL"] != "https://internal.example" || prof.Env["MixedCaseFlag"] != "YesValue" {
		t.Fatalf("expected case-preserved env keys, got %+v", prof.Env)
	}
}

func TestConfigProjectAndEnvOverrides(t *testing.T) {
	t.Parallel()
	dir := makePrivateDir(t)
	coordPath := filepath.Join(dir, CoordinatorConfigFilename)
	writeFileMode(t, coordPath, `mode: suggest
max_parallel: 2
wave_budget: 6
projects:
  MyRepoKey:
    mode: armed
    max_parallel: 4
    default_profile: claude
`, 0o600)

	projFile := filepath.Join(dir, "project-override.yaml")
	writeFileMode(t, projFile, "wave_budget: 10\n", 0o600)

	cfg, err := LoadCoordinatorConfig(LoadOptions{
		ConfigDir:         dir,
		ProjectKey:        "MyRepoKey",
		ProjectConfigPath: projFile,
		Environ: func() []string {
			return []string{
				"VRN_COORDINATOR_MAX_PARALLEL=5",
				"VRN_COORDINATOR_IDLE_TIMEOUT=3m",
			}
		},
	})
	if err != nil {
		t.Fatalf("LoadCoordinatorConfig: %v", err)
	}
	if cfg.Mode != ModeArmed {
		t.Fatalf("expected project override mode=armed, got %q", cfg.Mode)
	}
	if cfg.MaxParallel != 5 {
		t.Fatalf("expected env override max_parallel=5, got %d", cfg.MaxParallel)
	}
	if cfg.WaveBudget != 10 {
		t.Fatalf("expected project file override wave_budget=10, got %d", cfg.WaveBudget)
	}
	if cfg.DefaultProfile != "claude" {
		t.Fatalf("expected project override default_profile=claude, got %q", cfg.DefaultProfile)
	}
	if cfg.IdleTimeout != "3m" {
		t.Fatalf("expected env override idle_timeout=3m, got %q", cfg.IdleTimeout)
	}
}

func TestConfigRejectsUnknownEnvAndForbiddenTokens(t *testing.T) {
	t.Parallel()
	dir := makePrivateDir(t)

	_, err := LoadCoordinatorConfig(LoadOptions{
		ConfigDir: dir,
		Environ: func() []string {
			return []string{"VRN_COORDINATOR_NOT_A_FIELD=123"}
		},
	})
	if err == nil {
		t.Fatal("expected unknown VRN_COORDINATOR_* env var to be rejected")
	}

	runnersPath := filepath.Join(dir, RunnersConfigFilename)
	writeFileMode(t, runnersPath, `profiles:
  bad:
    binary: codex
    env_allow:
      - PATH
      - VRN_OPERATOR_TOKEN
`, 0o600)
	if _, err := LoadRunnersConfig(LoadOptions{ConfigDir: dir}); err == nil || !strings.Contains(err.Error(), "VRN_OPERATOR_TOKEN") {
		t.Fatalf("expected forbidden token rejection, got: %v", err)
	}
}

func TestAtomicSaveAndHotReloadWatcher(t *testing.T) {
	dir := makePrivateDir(t)
	coordPath := filepath.Join(dir, CoordinatorConfigFilename)

	initial := DefaultCoordinatorConfig()
	if err := SaveCoordinatorConfig(coordPath, initial); err != nil {
		t.Fatalf("SaveCoordinatorConfig: %v", err)
	}
	info, err := os.Stat(coordPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected saved file mode 0600, got %04o", info.Mode().Perm())
	}

	reloaded := make(chan CoordinatorConfig, 4)
	watcher, err := NewConfigWatcher(
		LoadOptions{ConfigDir: dir},
		func(c CoordinatorConfig, _ RunnersConfig) { reloaded <- c },
		nil,
	)
	if err != nil {
		t.Fatalf("NewConfigWatcher: %v", err)
	}
	defer watcher.Close()

	updated := initial
	updated.Mode = ModeArmed
	updated.MaxParallel = 4
	if err := SaveCoordinatorConfig(coordPath, updated); err != nil {
		t.Fatalf("SaveCoordinatorConfig update: %v", err)
	}

	select {
	case got := <-reloaded:
		if got.Mode != ModeArmed || got.MaxParallel != 4 {
			t.Fatalf("unexpected reloaded config: %+v", got)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for fsnotify hot-reload callback")
	}
}

func TestValidateCoordinatorConfigWaveBudgetBounds(t *testing.T) {
	t.Parallel()
	for _, okVal := range []int{0, 1, 500} {
		cfg := DefaultCoordinatorConfig()
		cfg.WaveBudget = okVal
		if err := ValidateCoordinatorConfig(cfg); err != nil {
			t.Fatalf("expected wave_budget=%d to be valid, got: %v", okVal, err)
		}
		v := okVal
		cfg2 := DefaultCoordinatorConfig()
		cfg2.Projects["demo"] = ProjectOverride{WaveBudget: &v}
		if err := ValidateCoordinatorConfig(cfg2); err != nil {
			t.Fatalf("expected project override wave_budget=%d to be valid, got: %v", okVal, err)
		}
	}
	for _, badVal := range []int{-1, 501} {
		cfg := DefaultCoordinatorConfig()
		cfg.WaveBudget = badVal
		if err := ValidateCoordinatorConfig(cfg); err == nil {
			t.Fatalf("expected wave_budget=%d to be rejected", badVal)
		}
		v := badVal
		cfg2 := DefaultCoordinatorConfig()
		cfg2.Projects["demo"] = ProjectOverride{WaveBudget: &v}
		if err := ValidateCoordinatorConfig(cfg2); err == nil {
			t.Fatalf("expected project override wave_budget=%d to be rejected", badVal)
		}
	}
}

func TestCoordinatorExecutionConfigPrecedence(t *testing.T) {
	dir := makePrivateDir(t)
	globalPath := filepath.Join(dir, CoordinatorConfigFilename)
	projectPath := filepath.Join(dir, "project.yaml")
	writeFileMode(t, globalPath, `chief_timeout: 70s
chief_deep_analysis_timeout: 4m
part_retry_cap: 3
projects:
  example:
    chief_timeout: 80s
    intake_timeout: 50s
    task_priorities:
      VRN-12: P2
`, 0o600)
	writeFileMode(t, projectPath, `chief_timeout: 85s
part_retry_cap: 4
task_priorities:
  VRN-13: P0
`, 0o600)
	cfg, err := LoadCoordinatorConfig(LoadOptions{
		ConfigDir: dir, ProjectKey: "example", ProjectConfigPath: projectPath,
		Environ: func() []string { return []string{"VRN_COORDINATOR_CHIEF_TIMEOUT=95s"} },
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ChiefTurnTimeout(CoalescedBatch{}, ""); got != 95*time.Second {
		t.Fatalf("normal Chief timeout=%s, want 95s", got)
	}
	if got := cfg.ChiefTurnTimeout(CoalescedBatch{}, "analyze"); got != 4*time.Minute {
		t.Fatalf("deep Chief timeout=%s, want 4m", got)
	}
	if cfg.IntakeExecutionTimeout() != 50*time.Second || cfg.EffectivePartRetryCap() != 4 {
		t.Fatalf("unexpected intake timeout %s or cap %d", cfg.IntakeExecutionTimeout(), cfg.EffectivePartRetryCap())
	}
	if len(cfg.TaskPriorities) != 1 || cfg.TaskPriorities["VRN-13"] != "P0" {
		t.Fatalf("task priorities = %v, want the project file's mapping", cfg.TaskPriorities)
	}
	other, err := LoadCoordinatorConfig(LoadOptions{ConfigDir: dir, ProjectKey: "another", Environ: func() []string { return nil }})
	if err != nil || len(other.TaskPriorities) != 0 {
		t.Fatalf("another project inherited priorities: %v (%v)", other.TaskPriorities, err)
	}
}

func TestCoordinatorExecutionConfigRejectsInvalidLimits(t *testing.T) {
	for _, tc := range []struct{ content, key string }{
		{"chief_timeout: 0s", "chief_timeout"},
		{"chief_deep_analysis_timeout: 31m", "chief_deep_analysis_timeout"},
		{"intake_timeout: -1s", "intake_timeout"},
		{"part_retry_cap: 0", "part_retry_cap"},
		{"part_retry_cap: 11", "part_retry_cap"},
		{"task_priorities: {VRN-1: P4}", "task_priorities"},
		{"task_priorities: {VRN-0: P1}", "task_priorities"},
	} {
		t.Run(tc.content, func(t *testing.T) {
			dir := makePrivateDir(t)
			path := filepath.Join(dir, "project.yaml")
			writeFileMode(t, path, tc.content+"\n", 0o600)
			_, err := LoadCoordinatorConfig(LoadOptions{ConfigDir: dir, ProjectConfigPath: path, Environ: func() []string { return nil }})
			if err == nil || !strings.Contains(err.Error(), tc.key) || !strings.Contains(err.Error(), path) {
				t.Fatalf("wanted path and key in validation error, got %v", err)
			}
		})
	}
}

func TestConfigContainerModePermissionsSymlinksAndFailClosed(t *testing.T) {
	t.Cleanup(func() { SetDefaultContainerMode(false) })

	// Kubernetes ConfigMap-style mount: 0755 dir, ..data symlink, 0440/0644 target files.
	cmDir := t.TempDir()
	if err := os.Chmod(cmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realDir := filepath.Join(cmDir, "..2026_12_27")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileMode(t, filepath.Join(realDir, CoordinatorConfigFilename), "mode: armed\nmax_parallel: 3\n", 0o644)
	writeFileMode(t, filepath.Join(realDir, RunnersConfigFilename), "default_profile: codex\nprofiles:\n  codex:\n    binary: codex\n", 0o440)
	if err := os.Symlink(filepath.Join(realDir, CoordinatorConfigFilename), filepath.Join(cmDir, CoordinatorConfigFilename)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(realDir, RunnersConfigFilename), filepath.Join(cmDir, RunnersConfigFilename)); err != nil {
		t.Fatal(err)
	}

	// Local mode rejects ConfigMap symlinks / 0644.
	if _, err := LoadCoordinatorConfig(LoadOptions{ConfigDir: cmDir, Environ: func() []string { return nil }}); !errors.Is(err, ErrInsecureConfigPath) {
		t.Fatalf("expected local mode to reject ConfigMap symlink, got: %v", err)
	}

	// 1. Container mode via DI setter loads both coordinator.yaml and runners.yaml.
	SetDefaultContainerMode(true)
	if !IsContainerMode() {
		t.Fatal("expected IsContainerMode() == true after SetDefaultContainerMode(true)")
	}
	coordCfg, err := LoadCoordinatorConfig(LoadOptions{ConfigDir: cmDir, Environ: func() []string { return nil }})
	if err != nil {
		t.Fatalf("container_mode DI LoadCoordinatorConfig: %v", err)
	}
	if coordCfg.Mode != ModeArmed || coordCfg.MaxParallel != 3 {
		t.Fatalf("unexpected container_mode coordinator config: %+v", coordCfg)
	}
	runnersCfg, err := LoadRunnersConfig(LoadOptions{ConfigDir: cmDir, Environ: func() []string { return nil }})
	if err != nil {
		t.Fatalf("container_mode DI LoadRunnersConfig: %v", err)
	}
	if runnersCfg.DefaultProfile != "codex" || runnersCfg.Profiles["codex"].Binary != "codex" {
		t.Fatalf("unexpected container_mode runners config: %+v", runnersCfg)
	}
	// SaveCoordinatorConfig still refuses writing through symlinks even in container_mode.
	if err := SaveCoordinatorConfig(filepath.Join(cmDir, CoordinatorConfigFilename), DefaultCoordinatorConfig()); !errors.Is(err, ErrInsecureConfigPath) {
		t.Fatalf("expected SaveCoordinatorConfig to refuse symlink in container_mode, got: %v", err)
	}
	SetDefaultContainerMode(false)

	// 2. Container mode via VRN_CONTAINER_MODE=true and VRN_COORDINATOR_CONFIG_DIR (no false unknown key).
	coordEnvCfg, err := LoadCoordinatorConfig(LoadOptions{
		Environ: func() []string {
			return []string{
				"VRN_CONTAINER_MODE=true",
				"VRN_COORDINATOR_CONFIG_DIR=" + cmDir,
			}
		},
	})
	if err != nil {
		t.Fatalf("container_mode via env: %v", err)
	}
	if coordEnvCfg.Mode != ModeArmed || coordEnvCfg.MaxParallel != 3 {
		t.Fatalf("unexpected env container_mode config: %+v", coordEnvCfg)
	}

	// 3. Container mode via VRN_MODE=remote also accepts ConfigMap mount.
	if _, err := LoadRunnersConfig(LoadOptions{
		ConfigDir: cmDir,
		Environ:   func() []string { return []string{"VRN_MODE=remote"} },
	}); err != nil {
		t.Fatalf("VRN_MODE=remote LoadRunnersConfig: %v", err)
	}

	// 4. Invalid VRN_CONTAINER_MODE fails closed.
	if _, err := LoadCoordinatorConfig(LoadOptions{
		ConfigDir: cmDir,
		Environ:   func() []string { return []string{"VRN_CONTAINER_MODE=maybe"} },
	}); err == nil || !strings.Contains(err.Error(), "VRN_CONTAINER_MODE") {
		t.Fatalf("expected invalid VRN_CONTAINER_MODE to fail closed, got: %v", err)
	}

	// 5. World-writable file (0646) and world-writable dir (0777) are rejected even in container_mode.
	wwDir := t.TempDir()
	if err := os.Chmod(wwDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileMode(t, filepath.Join(wwDir, CoordinatorConfigFilename), "mode: suggest\n", 0o646)
	if _, err := LoadCoordinatorConfig(LoadOptions{
		ConfigDir: wwDir,
		Environ:   func() []string { return []string{"VRN_CONTAINER_MODE=1"} },
	}); !errors.Is(err, ErrInsecureConfigPath) {
		t.Fatalf("expected world-writable file 0646 to be rejected in container_mode, got: %v", err)
	}

	wwParent := t.TempDir()
	if err := os.Chmod(wwParent, 0o777); err != nil {
		t.Fatal(err)
	}
	writeFileMode(t, filepath.Join(wwParent, CoordinatorConfigFilename), "mode: suggest\n", 0o644)
	if _, err := LoadCoordinatorConfig(LoadOptions{
		ConfigDir: wwParent,
		Environ:   func() []string { return []string{"VRN_CONTAINER_MODE=1"} },
	}); !errors.Is(err, ErrInsecureConfigPath) {
		t.Fatalf("expected world-writable dir 0777 to be rejected in container_mode, got: %v", err)
	}
}

func TestRenderEmbeddedOrUserPromptReturnsErrorWithoutPanic(t *testing.T) {
	isolateUserPromptsHome(t)
	logBuf := captureStandardLog(t)

	if _, err := renderEmbeddedOrUserPromptWithError("../escape.tmpl.md", nil); err == nil {
		t.Fatal("expected error for invalid prompt template name")
	}
	if _, err := renderEmbeddedOrUserPromptWithError("missing_template.tmpl.md", nil); err == nil {
		t.Fatal("expected error for missing embedded prompt template")
	}

	got := renderEmbeddedOrUserPrompt("missing_template.tmpl.md", nil)
	if got != "" {
		t.Fatalf("expected empty output on missing template, got %q", got)
	}
	if !strings.Contains(logBuf.String(), "failed to render prompt template") {
		t.Fatalf("expected logged template render error, got %q", logBuf.String())
	}
}
