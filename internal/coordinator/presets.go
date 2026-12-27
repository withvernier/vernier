package coordinator

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var builtinPresetOrder = []string{
	"codex",
	"claude",
	"agy",
	"agy-acp",
	"gemini-acp",
	"claude-acp",
	"codex-acp",
	"opencode-acp",
}

var fastBuiltinPresetOrder = []string{
	"agy-fast",
	"claude-haiku",
	"codex-mini",
}

// DefaultEnvAllow returns the safe allowlist of environment variables forwarded to child CLI agents.
// Operator and connector tokens are never included.
func DefaultEnvAllow() []string {
	return []string{"PATH", "HOME", "TERM", "LANG", "LC_ALL", "USER", "SHELL", "TMPDIR"}
}

// BuiltinPresets returns the built-in CLI and ACP runner presets.
// ACP presets omit permission bypass flags because acp.Gatekeeper mediates tool approvals.
func BuiltinPresets() map[string]RunnerProfile {
	allow := DefaultEnvAllow()
	return map[string]RunnerProfile{
		"codex": {
			Label:      "Codex CLI (codex)",
			Binary:     "codex",
			Args:       []string{"--sandbox", "workspace-write", "exec", "--json", "-"},
			Parser:     ParserCodexJSONL,
			PromptMode: PromptModeStdin,
			EnvAllow:   slices.Clone(allow),
		},
		"claude": {
			Label:      "Claude Code (claude)",
			Binary:     "claude",
			Args:       []string{"--dangerously-skip-permissions", "-p", "--output-format", "stream-json", "--verbose"},
			Parser:     ParserClaudeJSONL,
			PromptMode: PromptModeStdin,
			EnvAllow:   slices.Clone(allow),
		},
		"agy": {
			Label:      "Antigravity (agy)",
			Binary:     "agy",
			Args:       []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "-p={{prompt}}"},
			Parser:     ParserClaudeJSONL,
			PromptMode: PromptModeArg,
			EnvAllow:   slices.Clone(allow),
		},
		"agy-acp": {
			Label:      "Antigravity ACP (agy acp)",
			Binary:     "agy",
			Args:       []string{"acp", "--stdio"},
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
			EnvAllow:   slices.Clone(allow),
		},
		"gemini-acp": {
			Label:      "Gemini CLI ACP (gemini --acp)",
			Binary:     "gemini",
			Args:       []string{"--acp"},
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
			EnvAllow:   slices.Clone(allow),
		},
		"claude-acp": {
			Label:      "Claude Code ACP (claude-agent-acp)",
			Binary:     "claude-agent-acp",
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
			EnvAllow:   slices.Clone(allow),
		},
		"codex-acp": {
			Label:      "Codex ACP (codex-acp)",
			Binary:     "codex-acp",
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
			EnvAllow:   slices.Clone(allow),
		},
		"opencode-acp": {
			Label:      "OpenCode ACP (opencode acp)",
			Binary:     "opencode",
			Args:       []string{"acp"},
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
			EnvAllow:   slices.Clone(allow),
		},
	}
}

// FastBuiltinPresetOrder returns the deterministic order of built-in fast runner presets.
func FastBuiltinPresetOrder() []string {
	return slices.Clone(fastBuiltinPresetOrder)
}

// FastBuiltinPresets returns lightweight, low-latency CLI runner presets for Fast Chat and digest turns.
func FastBuiltinPresets() map[string]RunnerProfile {
	allow := DefaultEnvAllow()
	return map[string]RunnerProfile{
		"agy-fast": {
			Label:      "Antigravity Fast (agy --effort low)",
			Binary:     "agy",
			Args:       []string{"--dangerously-skip-permissions", "--effort", "low", "--output-format", "stream-json", "-p={{prompt}}"},
			Parser:     ParserClaudeJSONL,
			PromptMode: PromptModeArg,
			EnvAllow:   slices.Clone(allow),
		},
		"claude-haiku": {
			Label:      "Claude Code Haiku (claude --model haiku)",
			Binary:     "claude",
			Args:       []string{"--dangerously-skip-permissions", "--model", "haiku", "-p", "--output-format", "stream-json", "--verbose"},
			Parser:     ParserClaudeJSONL,
			PromptMode: PromptModeStdin,
			EnvAllow:   slices.Clone(allow),
		},
		"codex-mini": {
			Label:      "Codex Mini (codex --model codex-mini)",
			Binary:     "codex",
			Args:       []string{"--model", "codex-mini", "--sandbox", "workspace-write", "exec", "--json", "-"},
			Parser:     ParserCodexJSONL,
			PromptMode: PromptModeStdin,
			EnvAllow:   slices.Clone(allow),
		},
	}
}

// LookupFastBuiltinPreset returns a built-in fast runner preset by profile ID.
func LookupFastBuiltinPreset(id string) (RunnerProfile, bool) {
	prof, ok := FastBuiltinPresets()[strings.ToLower(strings.TrimSpace(id))]
	return prof, ok
}

// IsACPProfile reports whether a runner profile uses the ACP JSON-RPC transport.
func IsACPProfile(prof RunnerProfile) bool {
	return strings.EqualFold(strings.TrimSpace(prof.Parser), ParserACP) ||
		strings.EqualFold(strings.TrimSpace(prof.PromptMode), PromptModeACP)
}

// MergeProfiles merges built-in presets with user-configured profiles while preserving exact key casing.
func MergeProfiles(cfg RunnersConfig) map[string]RunnerProfile {
	merged := BuiltinPresets()
	for id, custom := range cfg.Profiles {
		if base, exists := merged[id]; exists {
			merged[id] = mergeProfileOverride(base, custom)
		} else {
			merged[id] = fillCustomProfileDefaults(id, custom)
		}
	}
	return merged
}

func fillCustomProfileDefaults(id string, custom RunnerProfile) RunnerProfile {
	if len(custom.EnvAllow) == 0 {
		custom.EnvAllow = DefaultEnvAllow()
	}
	parserEmpty := strings.TrimSpace(custom.Parser) == ""
	promptEmpty := strings.TrimSpace(custom.PromptMode) == ""
	if parserEmpty {
		if strings.EqualFold(strings.TrimSpace(custom.PromptMode), PromptModeACP) {
			custom.Parser = ParserACP
		} else {
			custom.Parser = ParserText
		}
	}
	if promptEmpty {
		if strings.EqualFold(strings.TrimSpace(custom.Parser), ParserACP) {
			custom.PromptMode = PromptModeACP
		} else {
			custom.PromptMode = PromptModeStdin
		}
	}
	if custom.Label == "" {
		custom.Label = id
	}
	return custom
}

func mergeProfileOverride(base, ov RunnerProfile) RunnerProfile {
	out := base
	if ov.Label != "" {
		out.Label = ov.Label
	}
	if ov.Binary != "" {
		out.Binary = ov.Binary
	}
	if ov.Args != nil {
		out.Args = slices.Clone(ov.Args)
	}
	if strings.TrimSpace(ov.Parser) != "" {
		out.Parser = ov.Parser
		if strings.TrimSpace(ov.PromptMode) == "" && strings.EqualFold(strings.TrimSpace(ov.Parser), ParserACP) {
			out.PromptMode = PromptModeACP
		}
	}
	if strings.TrimSpace(ov.PromptMode) != "" {
		out.PromptMode = ov.PromptMode
		if strings.TrimSpace(ov.Parser) == "" && strings.EqualFold(strings.TrimSpace(ov.PromptMode), PromptModeACP) {
			out.Parser = ParserACP
		}
	}
	if len(ov.EnvAllow) > 0 {
		out.EnvAllow = slices.Clone(ov.EnvAllow)
	}
	if len(ov.Env) > 0 {
		out.Env = make(map[string]string, len(ov.Env))
		for k, v := range ov.Env {
			out.Env[k] = v
		}
	}
	if ov.IdleTimeout != "" {
		out.IdleTimeout = ov.IdleTimeout
	}
	if ov.MaxRuntime != "" {
		out.MaxRuntime = ov.MaxRuntime
	}
	if ov.Enabled != nil {
		v := *ov.Enabled
		out.Enabled = &v
	}
	return out
}

// ResolveProfile selects the requested profile, falling back to default_profile or first available preset.
func ResolveProfile(cfg RunnersConfig, requested string, lookPath func(string) (string, error)) (string, RunnerProfile, bool) {
	merged := MergeProfiles(cfg)
	if id := strings.TrimSpace(requested); id != "" {
		if prof, ok := merged[id]; ok && prof.IsEnabled() {
			return id, prof, true
		}
		return "", RunnerProfile{}, false
	}
	if def := strings.TrimSpace(cfg.DefaultProfile); def != "" {
		if prof, ok := merged[def]; ok && prof.IsEnabled() {
			return def, prof, true
		}
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	for _, id := range builtinPresetOrder {
		if prof, ok := merged[id]; ok && prof.IsEnabled() {
			if _, err := lookPath(prof.Binary); err == nil {
				return id, prof, true
			}
		}
	}
	for _, id := range builtinPresetOrder {
		if prof, ok := merged[id]; ok && prof.IsEnabled() {
			return id, prof, true
		}
	}
	return "", RunnerProfile{}, false
}

// DetectRunners inspects built-in and custom profiles for binary availability and hook configuration.
func DetectRunners(cfg RunnersConfig, lookPath func(string) (string, error), projectDir string) []DetectedRunner {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	builtins := BuiltinPresets()
	merged := MergeProfiles(cfg)

	order := make([]string, 0, len(merged))
	seen := make(map[string]bool, len(merged))
	for _, id := range builtinPresetOrder {
		if _, ok := merged[id]; ok {
			order = append(order, id)
			seen[id] = true
		}
	}
	customKeys := make([]string, 0)
	for id := range merged {
		if !seen[id] {
			customKeys = append(customKeys, id)
		}
	}
	slices.Sort(customKeys)
	order = append(order, customKeys...)

	defaultID := strings.TrimSpace(cfg.DefaultProfile)
	out := make([]DetectedRunner, 0, len(order))
	for _, id := range order {
		prof := merged[id]
		resolved, err := lookPath(prof.Binary)
		hookSupported, hookStatus := detectHookStatus(id, prof, projectDir)
		label := prof.Label
		if label == "" {
			label = id
		}
		_, isBuiltin := builtins[id]
		out = append(out, DetectedRunner{
			ID:            id,
			Label:         label,
			Binary:        prof.Binary,
			ResolvedPath:  resolved,
			Available:     err == nil && prof.IsEnabled(),
			HookSupported: hookSupported,
			HookStatus:    hookStatus,
			Default:       defaultID != "" && id == defaultID,
			Builtin:       isBuiltin,
			Profile:       prof,
		})
	}
	return out
}

func detectHookStatus(profileID string, prof RunnerProfile, projectDir string) (bool, string) {
	if IsACPProfile(prof) {
		return true, HookStatusReady
	}
	key := strings.ToLower(strings.TrimSpace(profileID))
	bin := strings.ToLower(filepath.Base(strings.TrimSpace(prof.Binary)))
	var relPath string
	switch {
	case key == "agy" || bin == "agy":
		relPath = filepath.Join(".agents", "hooks.json")
	case key == "codex" || bin == "codex":
		relPath = filepath.Join(".codex", "hooks.json")
	case key == "claude" || bin == "claude":
		relPath = filepath.Join(".claude", "settings.json")
	default:
		return false, HookStatusUnsupported
	}
	if strings.TrimSpace(projectDir) == "" {
		return true, HookStatusNotConfigured
	}
	if _, err := os.Stat(filepath.Join(projectDir, relPath)); err == nil {
		return true, HookStatusReady
	}
	return true, HookStatusNotConfigured
}

// DryRunProfile verifies that a profile resolves to an executable binary and probes its version.
func DryRunProfile(ctx context.Context, profileID string, cfg RunnersConfig, lookPath func(string) (string, error)) DryRunResult {
	merged := MergeProfiles(cfg)
	prof, ok := merged[profileID]
	if !ok {
		return DryRunResult{
			ProfileID: profileID,
			Error:     fmt.Sprintf("профиль CLI-агента %q не найден", profileID),
		}
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	resolved, err := lookPath(prof.Binary)
	res := DryRunResult{
		ProfileID:    profileID,
		Binary:       prof.Binary,
		ResolvedPath: resolved,
		Args:         slices.Clone(prof.Args),
		Available:    err == nil && prof.IsEnabled(),
	}
	if err != nil {
		res.Error = fmt.Sprintf("бинарный файл %q не найден в PATH", prof.Binary)
		return res
	}
	if !prof.IsEnabled() {
		res.Error = fmt.Sprintf("профиль %q отключён в настройках", profileID)
		return res
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, resolved, "--version")
	out, cmdErr := cmd.CombinedOutput()
	line := strings.TrimSpace(string(out))
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if len(line) > 160 {
		line = line[:160]
	}
	if cmdErr == nil && line != "" {
		res.Version = line
	}
	return res
}
