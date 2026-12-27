//go:build darwin

package plugins

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var seatbeltExecPath = "/usr/bin/sandbox-exec"

func applyPlatformProcAttr(_ *exec.Cmd) {}

// WrapCommand generates a minimal macOS Seatbelt (.sb) profile in scratchDir and
// wraps binPath with /usr/bin/sandbox-exec when available, falling back cleanly
// to SandboxModeRlimitOnly if sandbox-exec is unavailable.
func WrapCommand(spec SandboxSpec, scratchDir, binPath string, args []string) (string, []string, SandboxMode, func(), error) {
	noop := func() {}
	if _, err := os.Stat(seatbeltExecPath); err != nil {
		return binPath, args, SandboxModeRlimitOnly, noop, nil
	}

	effectiveScratch := strings.TrimSpace(scratchDir)
	if effectiveScratch == "" {
		effectiveScratch = strings.TrimSpace(spec.ScratchDir)
	}
	if effectiveScratch == "" {
		return "", nil, SandboxModeNone, noop, fmt.Errorf("plugins sandbox: scratchDir is required")
	}
	if err := os.MkdirAll(effectiveScratch, 0o700); err != nil {
		return "", nil, SandboxModeNone, noop, fmt.Errorf("plugins sandbox: mkdir scratchDir: %w", err)
	}

	homeDir, _ := os.UserHomeDir()
	profileSpec := spec
	profileSpec.ScratchDir = effectiveScratch
	if profileSpec.PluginDir == "" && strings.TrimSpace(binPath) != "" {
		profileSpec.PluginDir = filepath.Dir(filepath.Clean(binPath))
	}
	profile, err := buildSeatbeltProfile(profileSpec, binPath, homeDir)
	if err != nil {
		return "", nil, SandboxModeNone, noop, err
	}

	f, err := os.CreateTemp(effectiveScratch, "vrn-sandbox-*.sb")
	if err != nil {
		return "", nil, SandboxModeNone, noop, fmt.Errorf("plugins sandbox: create profile: %w", err)
	}
	profilePath := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(profilePath)
		return "", nil, SandboxModeNone, noop, fmt.Errorf("plugins sandbox: chmod profile: %w", err)
	}
	if _, err := f.WriteString(profile); err != nil {
		_ = f.Close()
		_ = os.Remove(profilePath)
		return "", nil, SandboxModeNone, noop, fmt.Errorf("plugins sandbox: write profile: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(profilePath)
		return "", nil, SandboxModeNone, noop, fmt.Errorf("plugins sandbox: close profile: %w", err)
	}

	wrappedArgs := make([]string, 0, len(args)+3)
	wrappedArgs = append(wrappedArgs, "-f", profilePath, binPath)
	wrappedArgs = append(wrappedArgs, args...)
	return seatbeltExecPath, wrappedArgs, SandboxModeSeatbelt, func() { _ = os.Remove(profilePath) }, nil
}

func buildSeatbeltProfile(spec SandboxSpec, binPath, homeDir string) (string, error) {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow process-exec process-fork)\n")
	b.WriteString("(allow signal (target self))\n")
	b.WriteString("(allow sysctl-read)\n")
	b.WriteString("(allow file-read-metadata)\n")
	b.WriteString("(allow file-map-executable)\n")
	b.WriteString("(allow mach-lookup)\n")
	b.WriteString("(allow file-read* (literal \"/\"))\n")

	readPaths := []string{
		"/System", "/usr/lib", "/usr/bin", "/usr/share", "/opt/homebrew",
		"/Library/Preferences", "/private/etc", "/etc", "/private/var/db/dyld", "/dev",
	}
	if binPath != "" {
		readPaths = append(readPaths, expandMacPaths(filepath.Dir(filepath.Clean(binPath)))...)
	}
	if spec.PluginDir != "" {
		readPaths = append(readPaths, expandMacPaths(spec.PluginDir)...)
	}
	if spec.WorktreeRODir != "" {
		readPaths = append(readPaths, expandMacPaths(spec.WorktreeRODir)...)
	}
	scratchPaths := expandMacPaths(spec.ScratchDir)
	readPaths = append(readPaths, scratchPaths...)
	if err := writeSubpathRule(&b, "allow file-read*", readPaths); err != nil {
		return "", err
	}

	writePaths := append([]string{"/dev/null"}, scratchPaths...)
	if err := writeSubpathRule(&b, "allow file-write*", writePaths); err != nil {
		return "", err
	}

	// Explicit sensitive-directory and credential-file denials placed after broad allows (last-rule wins).
	if strings.TrimSpace(homeDir) != "" {
		var denyPaths []string
		for _, rel := range []string{".ssh", ".aws", ".gnupg"} {
			denyPaths = append(denyPaths, expandMacPaths(filepath.Join(homeDir, rel))...)
		}
		if err := writeSubpathRule(&b, "deny file-read*", denyPaths); err != nil {
			return "", err
		}
		if err := writeSubpathRule(&b, "deny file-write*", denyPaths); err != nil {
			return "", err
		}
		var denyLiterals []string
		for _, rel := range []string{
			filepath.Join(".vernier", "runtime.yaml"),
			filepath.Join(".vernier", "operator.token"),
			filepath.Join(".vernier", "connector.token"),
			filepath.Join(".vernier", "master.key"),
			filepath.Join(".vernier", "plugins-state.json"),
			filepath.Join(".vernier", "plugin-pins.json"),
		} {
			denyLiterals = append(denyLiterals, expandMacPaths(filepath.Join(homeDir, rel))...)
		}
		if err := writeLiteralRule(&b, "deny file-read*", denyLiterals); err != nil {
			return "", err
		}
		if err := writeLiteralRule(&b, "deny file-write*", denyLiterals); err != nil {
			return "", err
		}
	}
	// Block reading or writing runtime.yaml and *.token anywhere on disk (e.g. inside worktree or custom authRoot).
	b.WriteString("(deny file-read* file-write* (regex #\"(^|/)runtime\\.yaml$\") (regex #\"\\.token$\"))\n")

	switch strings.ToLower(strings.TrimSpace(spec.NetworkMode)) {
	case "", "none":
		b.WriteString("(deny network*)\n")
	case "loopback":
		b.WriteString("(deny network*)\n")
		b.WriteString("(allow network* (local ip \"localhost:*\") (remote ip \"localhost:*\"))\n")
	default:
		b.WriteString("(allow network-outbound)\n(allow system-socket)\n")
	}
	return b.String(), nil
}

func expandMacPaths(raw string) []string {
	cleaned := filepath.Clean(strings.TrimSpace(raw))
	if cleaned == "" || cleaned == "." {
		return nil
	}
	out := []string{cleaned}
	if abs, err := filepath.Abs(cleaned); err == nil && abs != cleaned {
		out = append(out, abs)
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != cleaned {
		out = append(out, resolved)
	}
	return out
}

func writeSubpathRule(b *strings.Builder, action string, paths []string) error {
	return writePathRule(b, action, "subpath", paths)
}

func writeLiteralRule(b *strings.Builder, action string, paths []string) error {
	return writePathRule(b, action, "literal", paths)
}

func writePathRule(b *strings.Builder, action, kind string, paths []string) error {
	seen := make(map[string]struct{}, len(paths))
	var quoted []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		q, err := quoteSeatbeltString(p)
		if err != nil {
			return err
		}
		quoted = append(quoted, "("+kind+" "+q+")")
	}
	if len(quoted) == 0 {
		return nil
	}
	b.WriteByte('(')
	b.WriteString(action)
	for _, expr := range quoted {
		b.WriteByte(' ')
		b.WriteString(expr)
	}
	b.WriteString(")\n")
	return nil
}

func quoteSeatbeltString(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", fmt.Errorf("plugins sandbox: invalid control character in path %q", s)
	}
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`, nil
}
