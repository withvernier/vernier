package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HeaderRepoHash carries the SHA-256 hash of the Desk server's canonical git repository root.
const HeaderRepoHash = "X-VRN-Repo-Hash"

const defaultListenPort = "8791"

// RuntimePortRecord is the JSON payload published under ~/.vernier/runtime/ports/<sha16>.json.
type RuntimePortRecord struct {
	Repo     string `json:"repo"`
	RepoHash string `json:"repo_hash"`
	Port     int    `json:"port"`
	PID      int    `json:"pid"`
}

var appListenPorts sync.Map

// SetListenPort records the active HTTP listen port for this App instance.
func (a *App) SetListenPort(port string) {
	if a == nil {
		return
	}
	trimmed := strings.TrimSpace(port)
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > 65535 {
		appListenPorts.Delete(a)
		return
	}
	appListenPorts.Store(a, strconv.Itoa(n))
}

// ListenPort returns the active HTTP listen port as a decimal string, or "8791" when unset.
func (a *App) ListenPort() string {
	if a == nil {
		return defaultListenPort
	}
	if v, ok := appListenPorts.Load(a); ok {
		if port, ok := v.(string); ok && port != "" {
			return port
		}
	}
	return defaultListenPort
}

// CanonicalRepoRoot resolves symlinks and, for git repositories and worktrees,
// maps the path to the canonical main repository root via git-common-dir.
func CanonicalRepoRoot(path string) string {
	cleaned := canonicalCleanPath(path)
	if cleaned == "" {
		return ""
	}
	if root, ok := resolveGitCommonRepoRoot(cleaned); ok {
		return root
	}
	return cleaned
}

// RepoRootHash returns the lowercase 64-char hex SHA-256 digest of canonicalRoot.
func RepoRootHash(canonicalRoot string) string {
	trimmed := strings.TrimSpace(canonicalRoot)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

// RegisterRuntimePort records the active listen port on App and, in project mode,
// publishes ~/.vernier/runtime/ports/<sha16>.json. The returned cleanup removes
// the file only if it still belongs to this process and port.
func (a *App) RegisterRuntimePort(port int) func() {
	return a.RegisterRuntimePortInDir(defaultRuntimePortsDir(), port)
}

// RegisterRuntimePortInDir records the active listen port on App and publishes
// the runtime port record inside dir when running in project mode.
func (a *App) RegisterRuntimePortInDir(dir string, port int) func() {
	if a == nil {
		return func() {}
	}
	portStr := ""
	if port >= 1 && port <= 65535 {
		portStr = strconv.Itoa(port)
	}
	a.SetListenPort(portStr)
	cleanupPort := func() {
		if portStr != "" {
			appListenPorts.CompareAndDelete(a, portStr)
		}
	}
	repoPath := a.projectRepoPath()
	if repoPath == "" || port < 1 || port > 65535 || strings.TrimSpace(dir) == "" {
		var once sync.Once
		return func() { once.Do(cleanupPort) }
	}
	canonical := CanonicalRepoRoot(repoPath)
	hash := RepoRootHash(canonical)
	if len(hash) < 16 {
		var once sync.Once
		return func() { once.Do(cleanupPort) }
	}
	rec := RuntimePortRecord{
		Repo:     canonical,
		RepoHash: hash,
		Port:     port,
		PID:      os.Getpid(),
	}
	filePath := filepath.Join(dir, hash[:16]+".json")
	if err := writeRuntimePortRecord(dir, filePath, rec); err != nil {
		log.Printf("vrn-desk: runtime port registry write skipped: %v", err)
		var once sync.Once
		return func() { once.Do(cleanupPort) }
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			cleanupPort()
			removeOwnedRuntimePortRecord(filePath, rec.PID, rec.Port)
		})
	}
}

func (a *App) withProjectIdentityHeader(next http.Handler) http.Handler {
	repoPath := a.projectRepoPath()
	if repoPath == "" {
		return next
	}
	hash := RepoRootHash(CanonicalRepoRoot(repoPath))
	if hash == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(HeaderRepoHash, hash)
		next.ServeHTTP(w, r)
	})
}

func (a *App) projectRepoPath() string {
	if a == nil || a.project == "" {
		return ""
	}
	repo, ok := a.repos[a.project]
	if !ok {
		return ""
	}
	return strings.TrimSpace(repo.Path)
}

func defaultRuntimePortsDir() string {
	if override := strings.TrimSpace(os.Getenv("VRN_RUNTIME_PORTS_DIR")); override != "" {
		return override
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".vernier", "runtime", "ports")
}

func writeRuntimePortRecord(dir, filePath string, rec RuntimePortRecord) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".port-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filePath); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}

func removeOwnedRuntimePortRecord(filePath string, pid, port int) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return
	}
	var current RuntimePortRecord
	if json.Unmarshal(raw, &current) != nil {
		return
	}
	if current.PID == pid && current.Port == port {
		_ = os.Remove(filePath)
	}
}

func canonicalCleanPath(p string) string {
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

func resolveGitCommonRepoRoot(absDir string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", absDir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"rev-parse", "--git-common-dir")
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
	common := strings.TrimSpace(string(out))
	if common == "" {
		return "", false
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(absDir, common)
	}
	common = canonicalCleanPath(common)
	if filepath.Base(common) == ".git" {
		return canonicalCleanPath(filepath.Dir(common)), true
	}
	return common, true
}
