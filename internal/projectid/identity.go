// Package projectid defines how Desk and the CLI identify a local checkout
// and address its runtime port record.
package projectid

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// HeaderRepoHash identifies the project served by Desk.
const HeaderRepoHash = "X-VRN-Repo-Hash"

// PortRecord is the JSON payload published under ~/.vernier/runtime/ports/<sha16>.json.
type PortRecord struct {
	Repo     string `json:"repo"`
	RepoHash string `json:"repo_hash"`
	Port     int    `json:"port"`
	PID      int    `json:"pid"`
}

// Resolve returns the main repository root shared by linked worktrees.
// Outside Git it returns the cleaned path and false. Port lookup requires
// a verified Git root, whereas Desk can also identify a plain directory.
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

// WorktreeRoot identifies the checkout boundary for local port overrides.
// The caller supplies a cleaned absolute path.
func WorktreeRoot(dir string) (string, bool) {
	return gitPath(dir, "--show-toplevel")
}

// Hash returns the lowercase 64-char hex SHA-256 digest of canonicalRoot.
func Hash(canonicalRoot string) string {
	trimmed := strings.TrimSpace(canonicalRoot)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

// PortsDir resolves the registry shared by Desk and CLI processes.
func PortsDir() string {
	if override := strings.TrimSpace(os.Getenv("VRN_RUNTIME_PORTS_DIR")); override != "" {
		return override
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".vernier", "runtime", "ports")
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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", absDir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"rev-parse", flag)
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
		return "", false
	}
	val := strings.TrimSpace(string(out))
	if val == "" {
		return "", false
	}
	if !filepath.IsAbs(val) {
		val = filepath.Join(absDir, val)
	}
	return CleanPath(val), true
}
