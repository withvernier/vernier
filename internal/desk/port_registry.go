package desk

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"vernier/internal/projectid"
)

// HeaderRepoHash carries the SHA-256 hash of the Desk server's canonical git repository root.
const HeaderRepoHash = projectid.HeaderRepoHash

const defaultListenPort = "8791"

// RuntimePortRecord is the JSON payload published under ~/.vernier/runtime/ports/<sha16>.json.
type RuntimePortRecord = projectid.PortRecord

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
	root, _ := projectid.Resolve(path)
	return root
}

// RepoRootHash returns the lowercase 64-char hex SHA-256 digest of canonicalRoot.
func RepoRootHash(canonicalRoot string) string {
	return projectid.Hash(canonicalRoot)
}

// RegisterRuntimePort records the active listen port on App and, in project mode,
// publishes ~/.vernier/runtime/ports/<sha16>.json. The returned cleanup removes
// the file only if it still belongs to this process and port.
func (a *App) RegisterRuntimePort(port int) func() {
	return a.RegisterRuntimePortInDir(projectid.PortsDir(), port)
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
