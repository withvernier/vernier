package runtime

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"vernier/internal/desk/deskkit"
)

// RunnerPresetInfo describes an allowlisted CLI agent preset and its local availability.
type RunnerPresetInfo struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Binary    string `json:"binary"`
	Available bool   `json:"available"`
}

// Each preset ID is also the only executable name allowed for that preset.
var catalog = []struct {
	id, label string
	args      []string
}{
	{"agy", "Antigravity (agy)", []string{"--dangerously-skip-permissions", "-p", "--"}},
	{"codex", "Codex CLI (codex)", []string{"--sandbox", "workspace-write", "exec", "--"}},
	{"claude", "Claude Code (claude)", []string{"--dangerously-skip-permissions", "-p", "--"}},
}

// Presets resolves the built-in CLI commands. Its zero value uses the host PATH.
type Presets struct {
	LookPath func(string) (string, error)
	// ResolveOverride is called only for known presets, after normalization.
	ResolveOverride func(preset, prompt string) (string, []string, error)
}

func (p Presets) lookup(binary string) (string, error) {
	if p.LookPath == nil {
		return exec.LookPath(binary)
	}
	return p.LookPath(binary)
}

// List reports availability in the same order used by Desk.
func (p Presets) List() []RunnerPresetInfo {
	out := make([]RunnerPresetInfo, 0, len(catalog))
	for _, spec := range catalog {
		_, err := p.lookup(spec.id)
		out = append(out, RunnerPresetInfo{ID: spec.id, Label: spec.label, Binary: spec.id, Available: err == nil})
	}
	return out
}

// Command keeps the entire prompt after the option terminator as one argument.
func (p Presets) Command(presetID, prompt string) (string, []string, error) {
	id := strings.ToLower(strings.TrimSpace(presetID))
	for _, spec := range catalog {
		if id != spec.id {
			continue
		}
		if p.ResolveOverride != nil {
			return p.ResolveOverride(spec.id, prompt)
		}
		binary, err := p.lookup(spec.id)
		if err != nil {
			return "", nil, deskkit.Problem(fmt.Sprintf("CLI-агент %s (%s) не найден в PATH", spec.id, spec.id))
		}
		return binary, append(slices.Clone(spec.args), prompt), nil
	}
	names := make([]string, len(catalog))
	for i, spec := range catalog {
		names[i] = spec.id
	}
	return "", nil, deskkit.Problem("Неизвестный пресет CLI-агента (разрешены только: " + strings.Join(names, ", ") + ")")
}
