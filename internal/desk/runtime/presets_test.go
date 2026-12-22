package runtime

import (
	"errors"
	"os/exec"
	"slices"
	"testing"

	"vernier/internal/desk/deskkit"
)

func TestPresetsAvailability(t *testing.T) {
	p := Presets{LookPath: func(name string) (string, error) {
		if name == "codex" {
			return "", exec.ErrNotFound
		}
		return "/test/" + name, nil
	}}
	want := []RunnerPresetInfo{
		{ID: "agy", Binary: "agy", Label: "Antigravity (agy)", Available: true},
		{ID: "codex", Binary: "codex", Label: "Codex CLI (codex)"},
		{ID: "claude", Binary: "claude", Label: "Claude Code (claude)", Available: true},
	}
	if got := p.List(); !slices.Equal(got, want) {
		t.Fatalf("presets = %+v, want %+v", got, want)
	}
	t.Setenv("PATH", t.TempDir())
	bin, args, err := (Presets{}).Command("codex", "ask")
	if bin != "" || args != nil || err != deskkit.Problem("CLI-агент codex (codex) не найден в PATH") {
		t.Fatalf("unavailable preset: %q, %q, %v", bin, args, err)
	}
}

func TestPresetsRejectUnknownBeforeLookupOrOverride(t *testing.T) {
	p := Presets{
		LookPath:        func(name string) (string, error) { t.Errorf("looked up %q", name); return "", exec.ErrNotFound },
		ResolveOverride: func(id, prompt string) (string, []string, error) { t.Errorf("resolved %q", id); return "", nil, nil },
	}
	for _, raw := range []string{"", "/tmp/agy", "codex --version", "sh", "claude;cmd"} {
		for _, resolver := range []Presets{p, {LookPath: p.LookPath}} {
			bin, args, err := resolver.Command(raw, "hello")
			if bin != "" || args != nil || err != deskkit.Problem("Неизвестный пресет CLI-агента (разрешены только: agy, codex, claude)") {
				t.Fatalf("unknown preset %q: %q, %q, %v", raw, bin, args, err)
			}
		}
	}
}

func TestPresetsCommandPreservesPromptAndArguments(t *testing.T) {
	const prompt = "--version\n$(echo test) 'quoted text'"
	p := Presets{LookPath: func(name string) (string, error) { return "/test/" + name, nil }}
	for _, tc := range []struct {
		id, binary string
		args       []string
	}{
		{" AGY ", "agy", []string{"--dangerously-skip-permissions", "-p", "--", prompt}},
		{"codex", "codex", []string{"--sandbox", "workspace-write", "exec", "--", prompt}},
		{"claude", "claude", []string{"--dangerously-skip-permissions", "-p", "--", prompt}},
	} {
		for range 2 {
			bin, args, err := p.Command(tc.id, prompt)
			if err != nil || bin != "/test/"+tc.binary || !slices.Equal(args, tc.args) {
				t.Fatalf("%s: %q, %q, %v", tc.id, bin, args, err)
			}
			args[0] = "changed by caller"
		}
	}
	expected := errors.New("override unavailable")
	p.ResolveOverride = func(id, input string) (string, []string, error) {
		if id != "codex" || input != prompt {
			t.Errorf("override arguments %q, %q", id, input)
		}
		return "", nil, expected
	}
	if _, _, err := p.Command(" Codex ", prompt); err != expected {
		t.Fatalf("override returned %v", err)
	}
}
