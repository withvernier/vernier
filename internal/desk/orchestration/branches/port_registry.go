package branches

import (
	"encoding/json"
	"flag"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/project"
	"vernier/internal/projectid"
)

// HeaderRepoHash carries the SHA-256 hash of the Desk server's canonical git repository root.
const HeaderRepoHash = projectid.HeaderRepoHash

// HeaderRepoFullName identifies the primary repository independent of its checkout.
const HeaderRepoFullName = projectid.HeaderRepoFullName

// HeaderProjectID carries the logical project identifier (UUID or slug) served by Desk.
const HeaderProjectID = "X-VRN-Project-ID"

const externalConsumerRole deskkit.PrincipalRole = "external_consumer"

const DefaultListenPort = "8791"

// RuntimePortRecord is the JSON payload published under ~/.vernier/runtime/ports/<sha16>.json.
type RuntimePortRecord = projectid.PortRecord

// Serialize publication and cleanup of the same project's runtime file.
type RuntimePort struct {
	mu      sync.Mutex
	current *string
}

// SetListenPort records the active HTTP listen port on App.
func (a *Service) SetListenPort(port string) {
	if a == nil {
		return
	}
	a.ListenPortState.mu.Lock()
	defer a.ListenPortState.mu.Unlock()
	n, err := strconv.Atoi(strings.TrimSpace(port))
	if err != nil || n < 1 || n > 65535 {
		a.ListenPortState.current = nil
		return
	}
	canonical := strconv.Itoa(n)
	a.ListenPortState.current = &canonical
}

// ListenPort returns the active HTTP listen port in decimal or the default.
func (a *Service) ListenPort() string {
	if a != nil {
		a.ListenPortState.mu.Lock()
		defer a.ListenPortState.mu.Unlock()
		if port := a.ListenPortState.current; port != nil {
			return *port
		}
	}
	return DefaultListenPort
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
func (a *Service) RegisterRuntimePort(port int) func() {
	return a.RegisterRuntimePortInDir(projectid.PortsDir(), port)
}

// RegisterRuntimePortInDir records the active listen port on App and publishes
// the runtime port record inside dir when running in project mode.
func (a *Service) RegisterRuntimePortInDir(dir string, port int) func() {
	if a == nil {
		return func() {}
	}
	a.ListenPortState.mu.Lock()
	defer a.ListenPortState.mu.Unlock()
	if port < 1 || port > 65535 {
		a.ListenPortState.current = nil
		return func() {}
	}
	// A registration has its own identity even when the OS reuses a port.
	portStr := strconv.Itoa(port)
	a.ListenPortState.current = &portStr
	var published string
	rec := RuntimePortRecord{Port: port, PID: os.Getpid()}
	if repoPath := a.ProjectRepoPath(); repoPath != "" && strings.TrimSpace(dir) != "" {
		a.describeProject(&rec, repoPath)
		if len(rec.RepoHash) >= 16 {
			filePath := filepath.Join(dir, rec.RepoHash[:16]+".json")
			if err := WriteRuntimePortRecord(dir, filePath, rec); err != nil {
				log.Printf("vrn-desk: runtime port registry write skipped: %v", err)
			} else {
				published = filePath
			}
		}
	}
	return sync.OnceFunc(func() {
		a.ListenPortState.mu.Lock()
		defer a.ListenPortState.mu.Unlock()
		if a.ListenPortState.current == &portStr {
			a.ListenPortState.current = nil
		} else if current := a.ListenPortState.current; current != nil && *current == portStr {
			return
		}
		if published != "" {
			removeOwnedRuntimePortRecord(published, rec.PID, rec.Port)
		}
	})
}

func (a *Service) describeProject(rec *RuntimePortRecord, repoPath string) {
	primary := projectid.IdentifyRepo(repoPath)
	rec.Repo, rec.RepoHash = primary.Repo, primary.RepoHash
	rec.RepoFullName, rec.RepoName, rec.RepoHost = primary.RepoFullName, primary.RepoName, primary.RepoHost
	rec.Repos = []projectid.RepoRecord{primary}
	seen := map[string]bool{primary.Repo: true}
	for _, key := range slices.Sorted(maps.Keys(a.Repos)) {
		if key == a.Project {
			continue
		}
		repo := projectid.IdentifyRepo(a.Repos[key].Path)
		if repo.Repo != "" && !seen[repo.Repo] {
			rec.Repos = append(rec.Repos, repo)
			seen[repo.Repo] = true
		}
	}

	rec.ProjectID = a.logicalProjectID()
	rec.ProjectName = filepath.Base(primary.Repo)
	host := "127.0.0.1:" + strconv.Itoa(rec.Port)
	for _, entry := range project.Directory(rec.ProjectID, host, &primary.Repo) {
		if entry.ID == rec.ProjectID {
			rec.ProjectName = entry.Name
			break
		}
	}
	rec.DataDir = a.runtimeDataDir()
	rec.ProjectSlug = projectSlug(rec.DataDir, rec.ProjectName)
	if rec.ProjectSlug == "" {
		// A valid display name can consist entirely of punctuation or symbols.
		rec.ProjectSlug = rec.ProjectID
	}
}

func (a *Service) runtimeDataDir() string {
	// vrn-desk passes its parsed -data value to OpenProject, including when
	// PostgreSQL is external. Embedded local Desk uses the root as its socket dir.
	if data := flag.Lookup("data"); data != nil {
		return projectid.CleanPath(data.Value.String())
	}
	if a.DB != nil {
		socket := a.DB.Config().ConnConfig.Host
		if filepath.IsAbs(socket) {
			if _, err := os.Stat(filepath.Join(socket, "desk.lock")); err == nil {
				return projectid.CleanPath(socket)
			}
		}
	}
	if dir := projectid.CleanPath(os.Getenv("VRN_DATA_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".vernier")
}

func projectSlug(dataDir, name string) string {
	// Keep the selector for existing per-project directories, including legacy
	// macOS names. The display name and repository identity are never truncated.
	parent := filepath.Dir(dataDir)
	if filepath.Base(filepath.Dir(parent)) == ".vernier" {
		switch filepath.Base(parent) {
		case "projects", "repos", "r":
			return filepath.Base(dataDir)
		}
	}
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
	})
	return strings.Join(words, "-")
}

// WithProjectIdentityHeader publishes Desk identity headers. The middleware
// uses the verified principal in the request context to identify external consumers.
func (a *Service) WithProjectIdentityHeader(next http.Handler) http.Handler {
	repo := projectid.IdentifyRepo(a.ProjectRepoPath())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deskkit.PrincipalFromContext(r.Context()).Role == externalConsumerRole {
			filtered := &externalConsumerResponse{ResponseWriter: w}
			filtered.stripProjectIdentity()
			defer filtered.stripProjectIdentity()
			next.ServeHTTP(filtered, r)
			return
		}
		if repo.RepoHash != "" {
			w.Header().Set(HeaderRepoHash, repo.RepoHash)
		}
		if repo.RepoFullName != "" {
			w.Header().Set(HeaderRepoFullName, repo.RepoFullName)
		}
		if projectID := a.logicalProjectID(); projectID != "" {
			w.Header().Set(HeaderProjectID, projectID)
		}
		next.ServeHTTP(w, r)
	})
}

// externalConsumerResponse filters headers again at each point that can commit them.
type externalConsumerResponse struct {
	http.ResponseWriter
}

func (w *externalConsumerResponse) stripProjectIdentity() {
	header := w.Header()
	for name := range header {
		if strings.EqualFold(name, HeaderRepoFullName) || strings.EqualFold(name, HeaderProjectID) || strings.EqualFold(name, HeaderRepoHash) {
			delete(header, name)
		}
	}
}

func (w *externalConsumerResponse) WriteHeader(status int) {
	w.stripProjectIdentity()
	w.ResponseWriter.WriteHeader(status)
}

func (w *externalConsumerResponse) Write(body []byte) (int, error) {
	w.stripProjectIdentity()
	return w.ResponseWriter.Write(body)
}

func (w *externalConsumerResponse) Flush() {
	_ = w.FlushError()
}

func (w *externalConsumerResponse) FlushError() error {
	w.stripProjectIdentity()
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *externalConsumerResponse) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (a *Service) logicalProjectID() string {
	if a == nil {
		return ""
	}
	if a.Identity != nil {
		if id := strings.TrimSpace(a.Identity.ProjectID); id != "" {
			return id
		}
	}
	return strings.TrimSpace(a.Project)
}

func (a *Service) ProjectRepoPath() string {
	if a == nil || a.Project == "" {
		return ""
	}
	repo, ok := a.Repos[a.Project]
	if !ok {
		return ""
	}
	return strings.TrimSpace(repo.Path)
}

func WriteRuntimePortRecord(dir, filePath string, rec RuntimePortRecord) error {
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

type ProjectIdentity = deskkit.ProjectIdentity

type ProjectEntry = project.ProjectEntry

func (a *Service) ProjectDirectory(host string) []ProjectEntry {
	var root *string
	if repo, ok := a.Repos[a.Project]; ok {
		root = &repo.Path
	}
	return project.Directory(a.Identity.ProjectID, host, root)
}

func (a *Service) ProjectRoutes(next http.Handler) http.Handler {
	return project.Routes(func() string { return a.Identity.ProjectID }, next)
}
