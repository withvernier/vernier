package coordinator

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBuiltinPresetsHaveHeadlessNonInteractiveFlags(t *testing.T) {
	t.Parallel()
	presets := BuiltinPresets()
	wantIDs := []string{"codex", "claude", "agy"}
	if !slices.Equal(builtinPresetOrder, wantIDs) {
		t.Fatalf("expected built-in runner order %v, got %v", wantIDs, builtinPresetOrder)
	}
	if len(presets) != len(wantIDs) {
		t.Fatalf("expected %d built-in presets, got %v", len(wantIDs), presets)
	}
	for _, id := range wantIDs {
		if _, ok := presets[id]; !ok {
			t.Fatalf("missing built-in preset %q", id)
		}
	}
	if !slices.Contains(presets["codex"].Args, "--full-auto") {
		t.Fatalf("codex preset must include --full-auto, got %v", presets["codex"].Args)
	}
	if !slices.Contains(presets["claude"].Args, "--dangerously-skip-permissions") {
		t.Fatalf("claude preset must include --dangerously-skip-permissions, got %v", presets["claude"].Args)
	}
	if !slices.Contains(presets["agy"].Args, "--dangerously-skip-permissions") {
		t.Fatalf("agy preset must include --dangerously-skip-permissions, got %v", presets["agy"].Args)
	}
	if presets["codex"].Parser != ParserCodexJSONL || presets["claude"].Parser != ParserClaudeJSONL {
		t.Fatalf("unexpected parsers: codex=%q claude=%q", presets["codex"].Parser, presets["claude"].Parser)
	}
	if presets["agy"].Parser != ParserClaudeJSONL {
		t.Fatalf("unexpected agy parser: %q", presets["agy"].Parser)
	}

	wantCodexArgs := []string{"exec", "--full-auto", "--json", "-"}
	if !slices.Equal(presets["codex"].Args, wantCodexArgs) || presets["codex"].PromptMode != PromptModeStdin {
		t.Fatalf("codex preset mismatch: args=%v prompt_mode=%q", presets["codex"].Args, presets["codex"].PromptMode)
	}

	wantClaudeArgs := []string{"--dangerously-skip-permissions", "-p", "--output-format", "stream-json", "--verbose"}
	if !slices.Equal(presets["claude"].Args, wantClaudeArgs) || presets["claude"].PromptMode != PromptModeStdin {
		t.Fatalf("claude preset mismatch: args=%v prompt_mode=%q", presets["claude"].Args, presets["claude"].PromptMode)
	}
	if slices.Index(presets["claude"].Args, "--dangerously-skip-permissions") >= slices.Index(presets["claude"].Args, "-p") {
		t.Fatalf("claude preset must place --dangerously-skip-permissions before -p, got %v", presets["claude"].Args)
	}

	wantAgyArgs := []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "-p={{prompt}}"}
	if !slices.Equal(presets["agy"].Args, wantAgyArgs) || presets["agy"].PromptMode != PromptModeArg {
		t.Fatalf("agy preset mismatch: args=%v prompt_mode=%q", presets["agy"].Args, presets["agy"].PromptMode)
	}

}

func TestDetectRunnersAndHookStatus(t *testing.T) {
	t.Parallel()
	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".agents", "hooks.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := RunnersConfig{
		DefaultProfile: "codex",
		Profiles: map[string]RunnerProfile{
			"pi-go": {Binary: "custom-cli", Args: []string{"{{prompt}}"}, PromptMode: PromptModeArg},
			"MyCustomRunner": {
				Label:  "My Runner",
				Binary: "my-cli",
			},
		},
	}

	look := func(name string) (string, error) {
		switch name {
		case "codex", "agy":
			return "/usr/local/bin/" + name, nil
		default:
			return "", errors.New("not found")
		}
	}

	detected := DetectRunners(cfg, look, projectDir)
	byID := map[string]DetectedRunner{}
	for _, r := range detected {
		byID[r.ID] = r
	}
	if !byID["codex"].Available || !byID["codex"].Default {
		t.Fatalf("expected codex available and default, got %+v", byID["codex"])
	}
	if !byID["agy"].Available || byID["agy"].HookStatus != HookStatusReady {
		t.Fatalf("expected agy available with ready hooks, got %+v", byID["agy"])
	}
	if byID["claude"].Available || byID["claude"].HookStatus != HookStatusNotConfigured {
		t.Fatalf("expected claude unavailable with not_configured hooks, got %+v", byID["claude"])
	}
	if got, ok := byID["pi-go"]; !ok || got.Builtin || got.Binary != "custom-cli" || got.Profile.PromptMode != PromptModeArg || !slices.Equal(got.Profile.Args, []string{"{{prompt}}"}) {
		t.Fatalf("expected explicit pi-go configuration preserved as a custom profile, got %+v", got)
	}
	if _, ok := byID["MyCustomRunner"]; !ok {
		t.Fatalf("expected custom runner MyCustomRunner preserved, got %+v", detected)
	}
}

func TestDryRunProfile(t *testing.T) {
	t.Parallel()
	cfg := DefaultRunnersConfig()
	resMissing := DryRunProfile(t.Context(), "codex", cfg, func(string) (string, error) {
		return "", errors.New("missing")
	})
	if resMissing.Available || resMissing.Error == "" {
		t.Fatalf("expected missing binary dry-run error, got %+v", resMissing)
	}

	// Use /bin/echo as a harmless executable probe.
	cfg.Profiles["echo-test"] = RunnerProfile{Binary: "echo", Args: []string{"hello"}}
	resOK := DryRunProfile(t.Context(), "echo-test", cfg, func(string) (string, error) {
		return "/bin/echo", nil
	})
	if !resOK.Available || resOK.Error != "" || resOK.ResolvedPath != "/bin/echo" {
		t.Fatalf("expected successful dry-run, got %+v", resOK)
	}
}
