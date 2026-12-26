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
	wantIDs := []string{"codex", "claude", "agy", "agy-acp", "gemini-acp", "claude-acp", "codex-acp", "opencode-acp"}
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
	if !slices.Contains(presets["codex"].Args, "--sandbox") || !slices.Contains(presets["codex"].Args, "workspace-write") {
		t.Fatalf("codex preset must include --sandbox workspace-write, got %v", presets["codex"].Args)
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

	wantCodexArgs := []string{"--sandbox", "workspace-write", "exec", "--json", "-"}
	if !slices.Equal(presets["codex"].Args, wantCodexArgs) || presets["codex"].PromptMode != PromptModeStdin {
		t.Fatalf("codex preset mismatch: args=%v prompt_mode=%q", presets["codex"].Args, presets["codex"].PromptMode)
	}
	if slices.Index(presets["codex"].Args, "--sandbox") >= slices.Index(presets["codex"].Args, "exec") {
		t.Fatalf("codex preset must place --sandbox before exec, got %v", presets["codex"].Args)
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

func TestBuiltinPresetsFastProfiles(t *testing.T) {
	t.Parallel()
	builtins := BuiltinPresets()
	fast := FastBuiltinPresets()
	wantOrder := []string{"agy-fast", "claude-haiku", "codex-mini"}
	if !slices.Equal(FastBuiltinPresetOrder(), wantOrder) {
		t.Fatalf("FastBuiltinPresetOrder() = %v, want %v", FastBuiltinPresetOrder(), wantOrder)
	}
	if len(fast) != len(wantOrder) {
		t.Fatalf("expected %d fast presets, got %d", len(wantOrder), len(fast))
	}
	wantEnv := DefaultEnvAllow()

	cases := []struct {
		id         string
		binary     string
		parser     string
		promptMode string
		args       []string
	}{
		{
			id:         "agy-fast",
			binary:     "agy",
			parser:     ParserClaudeJSONL,
			promptMode: PromptModeArg,
			args:       []string{"--dangerously-skip-permissions", "--effort", "low", "--output-format", "stream-json", "-p={{prompt}}"},
		},
		{
			id:         "claude-haiku",
			binary:     "claude",
			parser:     ParserClaudeJSONL,
			promptMode: PromptModeStdin,
			args:       []string{"--dangerously-skip-permissions", "--model", "haiku", "-p", "--output-format", "stream-json", "--verbose"},
		},
		{
			id:         "codex-mini",
			binary:     "codex",
			parser:     ParserCodexJSONL,
			promptMode: PromptModeStdin,
			args:       []string{"--model", "codex-mini", "--sandbox", "workspace-write", "exec", "--json", "-"},
		},
	}

	for _, tc := range cases {
		if _, leaked := builtins[tc.id]; leaked {
			t.Fatalf("BuiltinPresets() must not include fast preset %q directly", tc.id)
		}
		prof, ok := fast[tc.id]
		if !ok {
			t.Fatalf("missing fast preset %q", tc.id)
		}
		lookedUp, found := LookupFastBuiltinPreset(" " + tc.id + " ")
		if !found || lookedUp.Binary != prof.Binary || !slices.Equal(lookedUp.Args, prof.Args) {
			t.Fatalf("LookupFastBuiltinPreset(%q) = (%+v, %v), want %+v", tc.id, lookedUp, found, prof)
		}
		if prof.Binary != tc.binary || prof.Parser != tc.parser || prof.PromptMode != tc.promptMode || !slices.Equal(prof.Args, tc.args) {
			t.Fatalf("%s mismatch: got binary=%q parser=%q prompt_mode=%q args=%v", tc.id, prof.Binary, prof.Parser, prof.PromptMode, prof.Args)
		}
		if !slices.Equal(prof.EnvAllow, wantEnv) {
			t.Fatalf("%s EnvAllow = %v, want %v", tc.id, prof.EnvAllow, wantEnv)
		}
		if !prof.IsEnabled() {
			t.Fatalf("%s must be enabled by default", tc.id)
		}
	}
	if _, ok := LookupFastBuiltinPreset("unknown-fast"); ok {
		t.Fatal("LookupFastBuiltinPreset(unknown-fast) = true, want false")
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

func TestIsACPProfile(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		prof RunnerProfile
		want bool
	}{
		{name: "parser acp", prof: RunnerProfile{Parser: ParserACP}, want: true},
		{name: "prompt mode acp", prof: RunnerProfile{PromptMode: PromptModeACP}, want: true},
		{name: "case and whitespace insensitive", prof: RunnerProfile{Parser: " ACP "}, want: true},
		{name: "both acp", prof: RunnerProfile{Parser: ParserACP, PromptMode: PromptModeACP}, want: true},
		{name: "codex jsonl", prof: RunnerProfile{Parser: ParserCodexJSONL, PromptMode: PromptModeStdin}, want: false},
		{name: "claude jsonl", prof: RunnerProfile{Parser: ParserClaudeJSONL, PromptMode: PromptModeStdin}, want: false},
		{name: "empty", prof: RunnerProfile{}, want: false},
	}
	for _, tc := range cases {
		if got := IsACPProfile(tc.prof); got != tc.want {
			t.Fatalf("%s: IsACPProfile(%+v) = %v, want %v", tc.name, tc.prof, got, tc.want)
		}
	}
}

func TestMergeProfilesAutoPairsACPFields(t *testing.T) {
	t.Parallel()
	cfg := RunnersConfig{
		Profiles: map[string]RunnerProfile{
			"acp-from-parser": {Binary: "acp-cli", Parser: ParserACP},
			"acp-from-prompt": {Binary: "acp-cli", PromptMode: PromptModeACP},
			"plain-custom":    {Binary: "plain-cli"},
			"codex":           {Parser: ParserACP},
			"claude":          {PromptMode: PromptModeACP},
		},
	}

	merged := MergeProfiles(cfg)
	if got := merged["acp-from-parser"]; got.Parser != ParserACP || got.PromptMode != PromptModeACP {
		t.Fatalf("acp-from-parser expected paired acp, got parser=%q prompt_mode=%q", got.Parser, got.PromptMode)
	}
	if got := merged["acp-from-prompt"]; got.Parser != ParserACP || got.PromptMode != PromptModeACP {
		t.Fatalf("acp-from-prompt expected paired acp, got parser=%q prompt_mode=%q", got.Parser, got.PromptMode)
	}
	if got := merged["plain-custom"]; got.Parser != ParserText || got.PromptMode != PromptModeStdin {
		t.Fatalf("plain-custom expected text/stdin defaults, got parser=%q prompt_mode=%q", got.Parser, got.PromptMode)
	}
	if got := merged["codex"]; got.Parser != ParserACP || got.PromptMode != PromptModeACP {
		t.Fatalf("codex override expected paired acp, got parser=%q prompt_mode=%q", got.Parser, got.PromptMode)
	}
	if got := merged["claude"]; got.Parser != ParserACP || got.PromptMode != PromptModeACP {
		t.Fatalf("claude override expected paired acp, got parser=%q prompt_mode=%q", got.Parser, got.PromptMode)
	}
}

func TestDetectRunnersMarksACPProfileHooksReadyWithoutDiskHooks(t *testing.T) {
	t.Parallel()
	emptyProjectDir := t.TempDir()
	cfg := RunnersConfig{
		Profiles: map[string]RunnerProfile{
			"acp-agent": {
				Label:  "ACP Agent",
				Binary: "acp-agent",
				Parser: ParserACP,
			},
			"custom-text": {
				Label:      "Custom Text",
				Binary:     "custom-text",
				Parser:     ParserText,
				PromptMode: PromptModeStdin,
			},
		},
	}

	look := func(name string) (string, error) {
		return "/usr/local/bin/" + name, nil
	}

	detected := DetectRunners(cfg, look, emptyProjectDir)
	byID := make(map[string]DetectedRunner, len(detected))
	for _, r := range detected {
		byID[r.ID] = r
	}

	acpRunner, ok := byID["acp-agent"]
	if !ok {
		t.Fatalf("missing acp-agent in detected runners: %+v", detected)
	}
	if !acpRunner.HookSupported || acpRunner.HookStatus != HookStatusReady {
		t.Fatalf("expected acp-agent HookSupported=true and HookStatus=ready, got supported=%v status=%q", acpRunner.HookSupported, acpRunner.HookStatus)
	}
	if acpRunner.Profile.Parser != ParserACP || acpRunner.Profile.PromptMode != PromptModeACP {
		t.Fatalf("expected acp-agent profile paired with acp, got %+v", acpRunner.Profile)
	}

	// Builtins without disk hook files must remain not_configured; custom text remains unsupported.
	for _, builtinID := range []string{"codex", "claude", "agy"} {
		got := byID[builtinID]
		if !got.HookSupported || got.HookStatus != HookStatusNotConfigured {
			t.Fatalf("%s: expected HookSupported=true, HookStatus=not_configured, got supported=%v status=%q", builtinID, got.HookSupported, got.HookStatus)
		}
	}
	custom := byID["custom-text"]
	if custom.HookSupported || custom.HookStatus != HookStatusUnsupported {
		t.Fatalf("custom-text: expected HookSupported=false, HookStatus=unsupported, got supported=%v status=%q", custom.HookSupported, custom.HookStatus)
	}

	// ACP profile must still report HookStatusReady even when projectDir is empty.
	detectedNoDir := DetectRunners(cfg, look, "")
	for _, r := range detectedNoDir {
		if r.ID == "acp-agent" && (!r.HookSupported || r.HookStatus != HookStatusReady) {
			t.Fatalf("acp-agent with empty projectDir: got supported=%v status=%q", r.HookSupported, r.HookStatus)
		}
	}
}

func TestBuiltinACPPresetsUseGatekeeperWithoutBypassFlags(t *testing.T) {
	t.Parallel()
	presets := BuiltinPresets()
	wantEnv := DefaultEnvAllow()

	expected := []struct {
		id     string
		label  string
		binary string
		args   []string
	}{
		{id: "agy-acp", label: "Antigravity ACP (agy acp)", binary: "agy", args: []string{"acp", "--stdio"}},
		{id: "gemini-acp", label: "Gemini CLI ACP (gemini --acp)", binary: "gemini", args: []string{"--acp"}},
		{id: "claude-acp", label: "Claude Code ACP (claude-agent-acp)", binary: "claude-agent-acp", args: nil},
		{id: "codex-acp", label: "Codex ACP (codex-acp)", binary: "codex-acp", args: nil},
		{id: "opencode-acp", label: "OpenCode ACP (opencode acp)", binary: "opencode", args: []string{"acp"}},
	}

	for _, tc := range expected {
		prof, ok := presets[tc.id]
		if !ok {
			t.Fatalf("missing built-in ACP preset %q", tc.id)
		}
		if !IsACPProfile(prof) || prof.Parser != ParserACP || prof.PromptMode != PromptModeACP {
			t.Fatalf("%s: expected ACP profile, got parser=%q prompt_mode=%q", tc.id, prof.Parser, prof.PromptMode)
		}
		if prof.Label != tc.label || prof.Binary != tc.binary || !slices.Equal(prof.Args, tc.args) {
			t.Fatalf("%s: mismatch label=%q binary=%q args=%v", tc.id, prof.Label, prof.Binary, prof.Args)
		}
		if slices.Contains(prof.Args, "--dangerously-skip-permissions") || slices.Contains(prof.Args, "--full-auto") || slices.Contains(prof.Args, "--sandbox") {
			t.Fatalf("%s: ACP preset must not include permission bypass flags, got %v", tc.id, prof.Args)
		}
		if !slices.Equal(prof.EnvAllow, wantEnv) {
			t.Fatalf("%s: expected EnvAllow %v, got %v", tc.id, wantEnv, prof.EnvAllow)
		}
	}

	detected := DetectRunners(DefaultRunnersConfig(), func(name string) (string, error) {
		return "/usr/local/bin/" + name, nil
	}, t.TempDir())
	byID := make(map[string]DetectedRunner, len(detected))
	for _, r := range detected {
		byID[r.ID] = r
	}
	for _, tc := range expected {
		got, ok := byID[tc.id]
		if !ok {
			t.Fatalf("missing detected ACP runner %q", tc.id)
		}
		if !got.Builtin || !got.Available || !got.HookSupported || got.HookStatus != HookStatusReady {
			t.Fatalf("%s: expected builtin available ready ACP runner, got %+v", tc.id, got)
		}
	}

	idBase, profBase, ok := ResolveProfile(DefaultRunnersConfig(), "", func(name string) (string, error) {
		switch name {
		case "agy", "gemini", "claude-agent-acp":
			return "/usr/local/bin/" + name, nil
		default:
			return "", errors.New("not found")
		}
	})
	if !ok || idBase != "agy" || IsACPProfile(profBase) {
		t.Fatalf("expected ResolveProfile to prefer base CLI preset agy, got id=%q ok=%v prof=%+v", idBase, ok, profBase)
	}

	idACP, profACP, ok := ResolveProfile(DefaultRunnersConfig(), "", func(name string) (string, error) {
		if name == "gemini" {
			return "/usr/local/bin/gemini", nil
		}
		return "", errors.New("not found")
	})
	if !ok || idACP != "gemini-acp" || !IsACPProfile(profACP) {
		t.Fatalf("expected ResolveProfile to fall back to gemini-acp when base CLI binaries are absent, got id=%q ok=%v prof=%+v", idACP, ok, profACP)
	}
}
