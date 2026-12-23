package deskclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"vernier/internal/projectid"
)

const (
	HeaderRepoHash  = projectid.HeaderRepoHash
	HeaderProjectID = "X-VRN-Project-ID"
)

// ErrProjectIsolationMismatch indicates that the contacted vrn-desk server serves
// a different git repository than the caller's current working directory.
var ErrProjectIsolationMismatch = errors.New("ошибка изоляции проектов")

// RuntimePortRecord is the local discovery wire format. Older publishers only
// populate the path, hash, port and PID.
type RuntimePortRecord struct {
	Repo         string        `json:"repo"`
	RepoHash     string        `json:"repo_hash"`
	Port         int           `json:"port"`
	PID          int           `json:"pid"`
	ProjectID    string        `json:"project_id,omitempty"`
	ProjectName  string        `json:"project_name,omitempty"`
	ProjectSlug  string        `json:"project_slug,omitempty"`
	RepoFullName string        `json:"repo_full_name,omitempty"`
	RepoName     string        `json:"repo_name,omitempty"`
	DataDir      string        `json:"data_dir,omitempty"`
	Repos        []RuntimeRepo `json:"repos,omitempty"`
}

type RuntimeRepo struct {
	Repo         string `json:"repo"`
	RepoHash     string `json:"repo_hash"`
	RepoFullName string `json:"repo_full_name"`
	RepoName     string `json:"repo_name"`
}

// CanonicalGitRepoRoot resolves the canonical main git repository root for dir
// (handling symlinks, subdirectories, and linked worktrees via git-common-dir).
// It returns ("", false) when dir is not inside a git repository.
func CanonicalGitRepoRoot(dir string) (string, bool) {
	root, ok := projectid.Resolve(dir)
	if !ok {
		return "", false
	}
	return root, true
}

// RepoRootHash returns the lowercase 64-char hex SHA-256 digest of canonicalRoot.
func RepoRootHash(canonicalRoot string) string {
	return projectid.Hash(canonicalRoot)
}

const DefaultPort = 8791

// PortLookup resolves a live Desk for a working directory.
type PortLookup func(string) (int, bool)

// LiveRuntimePorts returns only private, correctly keyed records owned by live processes.
func LiveRuntimePorts() []RuntimePortRecord {
	dir := projectid.PortsDir()
	if !privateDir(dir) {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var records []RuntimePortRecord
	for _, entry := range entries {
		name := entry.Name()
		if len(name) != 16+len(".json") || !strings.HasSuffix(name, ".json") {
			continue
		}
		var rec RuntimePortRecord
		if json.Unmarshal(readPrivateFile(filepath.Join(dir, name)), &rec) != nil ||
			!ValidPort(rec.Port) || !filepath.IsAbs(rec.Repo) || !isPIDAlive(rec.PID) {
			continue
		}
		hash := RepoRootHash(projectid.CleanPath(rec.Repo))
		if !strings.EqualFold(hash, rec.RepoHash) || hash[:16]+".json" != name {
			continue
		}
		rec.RepoHash = hash
		records = append(records, rec)
	}
	return records
}

// LookupLiveRepoPort performs an exact checkout lookup, including linked worktrees.
func LookupLiveRepoPort(cwd string) (int, bool) {
	records := LiveRuntimePorts()
	if len(records) == 0 {
		return 0, false
	}
	root, ok := CanonicalGitRepoRoot(cwd)
	if !ok {
		return 0, false
	}
	rec, err := localSelector{}.choose(matchingHash(records, RepoRootHash(root)))
	return rec.Port, err == nil && rec.Port != 0
}

// repoFullName reads only the local origin setting. Never expose the authority,
// userinfo, query or fragment as part of a selector or diagnostic.
func repoFullName(root string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "config", "--local", "--no-includes", "--get", "remote.origin.url")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	raw, err := cmd.Output()
	fallback := filepath.Base(root)
	if err != nil {
		return fallback
	}
	origin := strings.TrimSpace(string(raw))
	var path string
	if strings.Contains(origin, "://") {
		if u, err := url.Parse(origin); err == nil && u.Hostname() != "" {
			path = u.Path
		}
	} else if host, rest, ok := strings.Cut(origin, ":"); ok && !strings.Contains(host, "/") {
		path, _, _ = strings.Cut(rest, "?")
		path, _, _ = strings.Cut(path, "#")
	}
	path = strings.TrimSuffix(strings.TrimPrefix(strings.Trim(path, "/"), "scm/"), ".git")
	if path == "" || strings.ContainsAny(path, "@:") {
		return fallback
	}
	return path
}

type localSelector struct {
	cwd, project, repo string
}

func (s localSelector) match(records []RuntimePortRecord) (RuntimePortRecord, error) {
	explicit := s.project != "" || s.repo != ""
	var full, name string
	if !explicit && len(records) > 0 {
		root, ok := CanonicalGitRepoRoot(s.cwd)
		if !ok {
			return RuntimePortRecord{}, nil
		}
		// A checkout may be the primary repository of one Desk and a
		// secondary repository of another. Collect both before deciding.
		if exact := matchingHash(records, RepoRootHash(root)); len(exact) > 0 {
			return s.choose(exact)
		}
		full = repoFullName(root)
		name = filepath.Base(full)
	}
	best := 0
	var matches []RuntimePortRecord
	for _, rec := range records {
		if s.project != "" && s.project != rec.ProjectID && s.project != rec.ProjectSlug && s.project != rec.ProjectName {
			continue
		}
		rank := func(repo RuntimeRepo) int {
			short := repo.RepoName
			if short == "" && repo.RepoFullName != "" {
				short = filepath.Base(repo.RepoFullName)
			}
			if explicit {
				if s.repo == "" || s.repo == repo.RepoHash || s.repo == repo.Repo ||
					s.repo == repo.RepoFullName || s.repo == short {
					return 1
				}
				return 0
			}
			switch {
			case repo.RepoFullName == full:
				return 2
			case short == name:
				return 1
			}
			return 0
		}
		score := rank(RuntimeRepo{rec.Repo, rec.RepoHash, rec.RepoFullName, rec.RepoName})
		for _, repo := range rec.Repos {
			score = max(score, rank(repo))
		}
		if score > best {
			matches = nil
			best = score
		}
		if score > 0 && score == best {
			matches = append(matches, rec)
		}
	}
	return s.choose(matches)
}

func matchingHash(records []RuntimePortRecord, hash string) []RuntimePortRecord {
	var matches []RuntimePortRecord
	for _, rec := range records {
		if rec.RepoHash == hash {
			matches = append(matches, rec)
			continue
		}
		for _, repo := range rec.Repos {
			if repo.RepoHash == hash {
				matches = append(matches, rec)
				break
			}
		}
	}
	return matches
}

func (s localSelector) choose(matches []RuntimePortRecord) (RuntimePortRecord, error) {
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		var msg strings.Builder
		msg.WriteString("ambiguous Desk target, specify --project, --repo or --port")
		for _, rec := range matches {
			fmt.Fprintf(&msg, "\nproject_name=%q project_slug=%q repo_full_name=%q repo=%q port=%d",
				rec.ProjectName, rec.ProjectSlug, rec.RepoFullName, rec.Repo, rec.Port)
		}
		return RuntimePortRecord{}, errors.New(msg.String())
	}
	if s.project != "" || s.repo != "" {
		return RuntimePortRecord{}, fmt.Errorf("no live Desk matches --project=%q --repo=%q", s.project, s.repo)
	}
	return RuntimePortRecord{}, nil
}

func (s localSelector) live(lookup PortLookup) (RuntimePortRecord, error) {
	rec, err := s.match(LiveRuntimePorts())
	if err == nil && rec.Port == 0 && lookup != nil {
		if port, ok := lookup(s.cwd); ok && ValidPort(port) {
			rec.Port = port
		}
	}
	return rec, err
}

// ResolveAutoClientPort is the integer-only compatibility API. Callers that
// need selector diagnostics use ResolveTarget.
func (lookup PortLookup) ResolveAutoClientPort(cwd string, explicitPort int, portExplicit bool) int {
	opts := TargetOptions{CWD: cwd, Port: explicitPort, PortExplicit: portExplicit}
	rec, _, err := resolveLocalAddress(opts, lookup)
	if err != nil {
		return 0
	}
	return rec.Port
}

func (lookup PortLookup) ResolveLocalClientPort(port int) (int, bool) {
	opts := TargetOptions{Port: port, PortExplicit: port != DefaultPort || hasExplicitPortFlag(os.Args[1:])}
	rec, pinned, _ := resolveLocalAddress(opts, lookup)
	return rec.Port, pinned
}

func IsConnectionRefused(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "connection refused")
}

func (lookup PortLookup) ReResolveLiveClientPort(cwd, currentOrigin string) (int, bool) {
	s := TargetOptions{CWD: cwd}.selector()
	rec, ok := s.replacement(lookup, currentOrigin, false)
	return rec.Port, ok
}

func (s localSelector) replacement(lookup PortLookup, origin string, liveOnly bool) (RuntimePortRecord, bool) {
	rec, err := s.live(lookup)
	if err != nil {
		return RuntimePortRecord{}, false
	}
	if rec.Port == 0 && !liveOnly {
		rec.Port, _ = readDotVernierPort(s.cwd)
	}
	if !ValidPort(rec.Port) || rec.Port == originPort(origin) {
		return RuntimePortRecord{}, false
	}
	return rec, true
}

func originPort(origin string) int {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil {
		return 0
	}
	port, ok := parsePortString(u.Port())
	if !ok {
		return 0
	}
	return port
}

func SleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// HasExplicitPortFlag reports whether args contain an explicit -port/--port CLI flag.
func HasExplicitPortFlag(args []string) bool {
	return hasExplicitPortFlag(args)
}

// IsEnvVRNPort reports whether port matches a valid VRN_PORT environment variable.
func IsEnvVRNPort(port int) bool {
	envPort, ok := parsePortString(os.Getenv("VRN_PORT"))
	return ok && port == envPort
}

func hasExplicitPortFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-port" || arg == "--port" ||
			strings.HasPrefix(arg, "-port=") || strings.HasPrefix(arg, "--port=") {
			return true
		}
	}
	return false
}

func readDotVernierPort(cwd string) (int, bool) {
	start := projectid.CleanPath(cwd)
	if start == "" {
		return 0, false
	}
	commonRoot, inGit := CanonicalGitRepoRoot(start)
	if !inGit {
		return parsePortFile(filepath.Join(start, ".vernier", "port"))
	}
	stopRoot := commonRoot
	if top, ok := projectid.WorktreeRoot(start); ok {
		stopRoot = top
	}
	cur := start
	for {
		if port, ok := parsePortFile(filepath.Join(cur, ".vernier", "port")); ok {
			return port, true
		}
		if cur == stopRoot {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if commonRoot != "" && commonRoot != stopRoot {
		return parsePortFile(filepath.Join(commonRoot, ".vernier", "port"))
	}
	return 0, false
}

func parsePortFile(path string) (int, bool) {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return 0, false
	}
	return parsePortString(string(raw))
}

func parsePortString(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	port, err := strconv.Atoi(trimmed)
	if err != nil || !ValidPort(port) {
		return 0, false
	}
	return port, true
}

func ValidPort(port int) bool {
	return port >= 1 && port <= 65535
}

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

type repoGuardTransport struct {
	origin            string
	remote            bool
	expectedProjectID string
	expectedHash      string
	selector          localSelector
	explicitToken     string
	base              http.RoundTripper

	once      sync.Once
	localHash string
	inGit     bool
}

func newRepoGuardTransport(origin string, base http.RoundTripper) *repoGuardTransport {
	return newRepoGuardTransportWithOptions(origin, false, "", base)
}

func newRepoGuardTransportWithOptions(origin string, remote bool, expectedProjectID string, base http.RoundTripper) *repoGuardTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &repoGuardTransport{
		origin:            origin,
		remote:            remote,
		expectedProjectID: strings.TrimSpace(expectedProjectID),
		base:              base,
	}
}

func (t *repoGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if expected := t.expectedProjectID; expected != "" {
		serverProjectID := strings.TrimSpace(res.Header.Get(HeaderProjectID))
		if serverProjectID != "" && !strings.EqualFold(expected, serverProjectID) {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			_ = res.Body.Close()
			return nil, fmt.Errorf(
				"%w: ожидался проект %q, но сервер %s обслуживает проект %q (проверьте --project или профиль)",
				ErrProjectIsolationMismatch, expected, t.origin, serverProjectID,
			)
		}
	}
	if t.remote {
		return res, nil
	}
	serverHash := strings.TrimSpace(res.Header.Get(HeaderRepoHash))
	if serverHash == "" {
		return res, nil
	}
	localHash, inGit := t.resolveLocalHash()
	if !inGit || localHash == "" {
		return res, nil
	}
	if !strings.EqualFold(localHash, serverHash) {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		_ = res.Body.Close()
		return nil, fmt.Errorf(
			"%w: текущий git-репозиторий не совпадает с vrn-desk на %s (проверьте VRN_PORT или откройте нужный репозиторий в Vernier)",
			ErrProjectIsolationMismatch, t.origin,
		)
	}
	return res, nil
}

func (t *repoGuardTransport) resolveLocalHash() (string, bool) {
	if t.expectedHash != "" {
		return t.expectedHash, true
	}
	t.once.Do(func() {
		cwd := t.selector.cwd
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		root, ok := CanonicalGitRepoRoot(cwd)
		if !ok {
			return
		}
		t.localHash = RepoRootHash(root)
		t.inGit = t.localHash != ""
	})
	return t.localHash, t.inGit
}

func (t *repoGuardTransport) CloseIdleConnections() {
	if idler, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		idler.CloseIdleConnections()
	}
}

func UnwrapProjectIsolationError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) && errors.Is(ue.Err, ErrProjectIsolationMismatch) {
		return ue.Err
	}
	return err
}
