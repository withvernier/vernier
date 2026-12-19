package desk

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/project"
	"vernier/internal/projectid"
)

// HeaderRepoHash carries the SHA-256 hash of the Desk server's canonical git repository root.
const HeaderRepoHash = projectid.HeaderRepoHash

const defaultListenPort = "8791"

// RuntimePortRecord is the JSON payload published under ~/.vernier/runtime/ports/<sha16>.json.
type RuntimePortRecord = projectid.PortRecord

// Serialize publication and cleanup of the same project's runtime file.
type runtimePort struct {
	mu      sync.Mutex
	current *string
}

// SetListenPort records the active HTTP listen port on App.
func (a *App) SetListenPort(port string) {
	if a == nil {
		return
	}
	a.listenPort.mu.Lock()
	defer a.listenPort.mu.Unlock()
	n, err := strconv.Atoi(strings.TrimSpace(port))
	if err != nil || n < 1 || n > 65535 {
		a.listenPort.current = nil
		return
	}
	canonical := strconv.Itoa(n)
	a.listenPort.current = &canonical
}

// ListenPort returns the active HTTP listen port in decimal or the default.
func (a *App) ListenPort() string {
	if a != nil {
		a.listenPort.mu.Lock()
		defer a.listenPort.mu.Unlock()
		if port := a.listenPort.current; port != nil {
			return *port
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
	a.listenPort.mu.Lock()
	defer a.listenPort.mu.Unlock()
	if port < 1 || port > 65535 {
		a.listenPort.current = nil
		return func() {}
	}
	// A registration has its own identity even when the OS reuses a port.
	portStr := strconv.Itoa(port)
	a.listenPort.current = &portStr
	var published string
	rec := RuntimePortRecord{Port: port, PID: os.Getpid()}
	if repoPath := a.projectRepoPath(); repoPath != "" && strings.TrimSpace(dir) != "" {
		rec.Repo = CanonicalRepoRoot(repoPath)
		rec.RepoHash = RepoRootHash(rec.Repo)
		if len(rec.RepoHash) >= 16 {
			filePath := filepath.Join(dir, rec.RepoHash[:16]+".json")
			if err := writeRuntimePortRecord(dir, filePath, rec); err != nil {
				log.Printf("vrn-desk: runtime port registry write skipped: %v", err)
			} else {
				published = filePath
			}
		}
	}
	return sync.OnceFunc(func() {
		a.listenPort.mu.Lock()
		defer a.listenPort.mu.Unlock()
		if a.listenPort.current == &portStr {
			a.listenPort.current = nil
		} else if current := a.listenPort.current; current != nil && *current == portStr {
			return
		}
		if published != "" {
			removeOwnedRuntimePortRecord(published, rec.PID, rec.Port)
		}
	})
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

type projectIdentity = deskkit.ProjectIdentity

func (a *App) bindProject(ctx context.Context, tx pgx.Tx, fresh bool) error {
	q := dbgen.New(tx)
	if fresh {
		if _, err := tx.Exec(ctx, mustLoadMigrationSQL("013_create_desk_project.sql")); err != nil {
			return err
		}
		if err := q.InsertDeskProject(ctx, a.project); err != nil {
			return err
		}
	}
	// Both IDs are assigned once in the same transaction, including on legacy databases.
	if _, err := tx.Exec(ctx, mustLoadMigrationSQL("014_alter_desk_project_ids.sql")); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, mustLoadExtraMigrationSQL("032_project_branches.sql")); err != nil {
		return err
	}
	repo, _ := a.primaryRepo()
	binding, err := project.LoadBinding(ctx, q, a.project, repo.Branch)
	if err != nil {
		return err
	}
	a.identity = binding.Identity
	a.setBranchMirror(binding.BaseBranch, binding.ActiveBranch)
	return nil
}

type projectEntry = project.ProjectEntry

func (a *App) projectDirectory(host string) []projectEntry {
	var root *string
	if repo, ok := a.repos[a.project]; ok {
		root = &repo.Path
	}
	return project.Directory(a.identity.ProjectID, host, root)
}

func (a *App) projectRoutes(next http.Handler) http.Handler {
	return project.Routes(func() string { return a.identity.ProjectID }, next)
}
