// Package projectid defines how Desk and the CLI identify a local checkout
// and address its runtime port record.
package projectid

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// HeaderRepoHash identifies the project served by Desk.
const HeaderRepoHash = "X-VRN-Repo-Hash"

// HeaderRepoFullName carries the host-independent name of the primary repository.
const HeaderRepoFullName = "X-VRN-Repo-Full-Name"

// RepoRecord identifies one checkout and its logical repository across clones.
type RepoRecord struct {
	Repo         string `json:"repo"`
	RepoHash     string `json:"repo_hash"`
	RepoFullName string `json:"repo_full_name"`
	RepoName     string `json:"repo_name"`
	RepoHost     string `json:"repo_host,omitempty"`
}

// PortRecord is the JSON payload published under ~/.vernier/runtime/ports/<sha16>.json.
// The flat repository fields describe Repos[0] and keep legacy records readable.
type PortRecord struct {
	Repo         string       `json:"repo"`
	RepoHash     string       `json:"repo_hash"`
	Port         int          `json:"port"`
	PID          int          `json:"pid"`
	ProjectID    string       `json:"project_id,omitempty"`
	ProjectName  string       `json:"project_name,omitempty"`
	ProjectSlug  string       `json:"project_slug,omitempty"`
	RepoFullName string       `json:"repo_full_name,omitempty"`
	RepoName     string       `json:"repo_name,omitempty"`
	RepoHost     string       `json:"repo_host,omitempty"`
	DataDir      string       `json:"data_dir,omitempty"`
	Repos        []RepoRecord `json:"repos,omitempty"`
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

// CanonicalRepoFullName returns origin's namespace and repository, or the
// unabridged main checkout directory name when no usable origin is configured.
func CanonicalRepoFullName(dir string) string {
	return IdentifyRepo(dir).RepoFullName
}

// IdentifyRepo reads only local Git metadata. Never publish the raw remote URL.
func IdentifyRepo(dir string) RepoRecord {
	root, inGit := Resolve(dir)
	if root == "" {
		return RepoRecord{}
	}
	var fullName, host string
	if inGit {
		// Git fetches from the first configured URL. --get alone returns the
		// last one, which can identify an unrelated push mirror.
		urls := gitOutput(root, "config", "--local", "--no-includes", "--null", "--get-all", "remote.origin.url")
		origin, _, _ := strings.Cut(urls, "\x00")
		fullName, host = parseOrigin(origin)
	}
	if fullName == "" {
		fullName = filepath.Base(root)
		if strings.IndexFunc(fullName, unicode.IsControl) >= 0 {
			fullName = ""
		}
	}
	rec := RepoRecord{Repo: root, RepoHash: Hash(root), RepoFullName: fullName, RepoHost: host}
	if fullName != "" {
		rec.RepoName = path.Base(fullName)
	}
	return rec
}

// Treat scp-style SSH aliases as hosts without expanding them or contacting SSH.
func parseOrigin(raw string) (fullName, host string) {
	if !strings.Contains(raw, "://") {
		authority, repo, ok := strings.Cut(raw, ":")
		if !ok || authority == "" || strings.ContainsAny(authority, "/\\?#") {
			return "", ""
		}
		raw = "ssh://" + authority + "/" + repo
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", ""
	}
	switch u.Scheme {
	case "ssh", "http", "https", "git":
	default:
		return "", ""
	}
	// Only the path and hostname may reach the registry or HTTP headers.
	// Reject ambiguous userinfo, traversal and encoded header controls.
	name := strings.Trim(u.Path, "/")
	if strings.ContainsAny(name, "@:\\?#") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ""
	}
	parts := strings.Split(name, "/")
	if len(parts) >= 3 && strings.EqualFold(parts[0], "scm") {
		parts = parts[1:]
	}
	last := len(parts) - 1
	parts[last] = strings.TrimSuffix(parts[last], ".git")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.TrimSpace(part) != part {
			return "", ""
		}
	}
	return strings.Join(parts, "/"), strings.ToLower(u.Hostname())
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
