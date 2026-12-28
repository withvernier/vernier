// Package projectid resolves canonical main Git repository roots shared by linked worktrees.
package projectid

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Resolve returns the main repository root shared by linked worktrees.
// Outside Git it returns the cleaned path and false.
func Resolve(dir string) (string, bool) {
	path := CleanPath(dir)
	if path == "" {
		return "", false
	}
	common, ok := gitPath(path, "--git-common-dir")
	if !ok {
		return path, false
	}
	if filepath.Base(common) == ".git" {
		return CleanPath(filepath.Dir(common)), true
	}
	return common, true
}

// CleanPath resolves symlinks when possible and preserves missing paths.
func CleanPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		trimmed = abs
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
		trimmed = resolved
	}
	return filepath.Clean(trimmed)
}

func gitPath(absDir, flag string) (string, bool) {
	val := gitOutput(absDir, "rev-parse", flag)
	if val == "" {
		return "", false
	}
	if !filepath.IsAbs(val) {
		val = filepath.Join(absDir, val)
	}
	return CleanPath(val), true
}

func gitOutput(absDir string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	base := []string{"-C", absDir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
