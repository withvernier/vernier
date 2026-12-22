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

type RuntimePortRecord = projectid.PortRecord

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

// LookupLiveRepoPort looks up the active vrn-desk port for the git repository
// containing cwd from ~/.vernier/runtime/ports/<sha16>.json, verifying repo hash
// match and PID liveness.
func LookupLiveRepoPort(cwd string) (int, bool) {
	return lookupLiveRepoPortInDir(projectid.PortsDir(), cwd)
}

const DefaultPort = 8791

// PortLookup resolves a live Desk for a working directory.
type PortLookup func(string) (int, bool)

func lookupLiveRepoPortInDir(dir, cwd string) (int, bool) {
	if strings.TrimSpace(dir) == "" {
		return 0, false
	}
	commonRoot, ok := CanonicalGitRepoRoot(cwd)
	if !ok {
		return 0, false
	}
	expectedHash := RepoRootHash(commonRoot)
	if len(expectedHash) < 16 {
		return 0, false
	}
	raw, err := os.ReadFile(filepath.Join(dir, expectedHash[:16]+".json"))
	if err != nil {
		return 0, false
	}
	var rec RuntimePortRecord
	if json.Unmarshal(raw, &rec) != nil {
		return 0, false
	}
	if rec.Port < 1 || rec.Port > 65535 {
		return 0, false
	}
	if !strings.EqualFold(strings.TrimSpace(rec.RepoHash), expectedHash) {
		return 0, false
	}
	if !isPIDAlive(rec.PID) {
		return 0, false
	}
	return rec.Port, true
}

// ResolveAutoClientPort resolves the target Desk port using the strict priority:
// 1. Explicit -port/--port flag
// 2. VRN_PORT environment variable
// 3. .vernier/port walking up to git root (and main repo root for worktrees)
// 4. Live ~/.vernier/runtime/ports/<sha16>.json (PID verified alive)
// 5. Fallback 8791.
func (lookupLivePortFn PortLookup) ResolveAutoClientPort(cwd string, explicitPort int, portExplicit bool) int {
	if portExplicit && ValidPort(explicitPort) {
		return explicitPort
	}
	if envPort, ok := parsePortString(os.Getenv("VRN_PORT")); ok {
		return envPort
	}
	if dotPort, ok := readDotVernierPort(cwd); ok {
		return dotPort
	}
	if livePort, ok := lookupLivePortFn(cwd); ok {
		return livePort
	}
	if ValidPort(explicitPort) {
		return explicitPort
	}
	return DefaultPort
}

func (lookupLivePortFn PortLookup) ResolveLocalClientPort(port int) (int, bool) {
	if port != DefaultPort {
		return port, true
	}
	if hasExplicitPortFlag(os.Args[1:]) {
		return port, true
	}
	if envPort, ok := parsePortString(os.Getenv("VRN_PORT")); ok {
		return envPort, true
	}
	cwd, err := os.Getwd()
	if err != nil {
		return port, false
	}
	return lookupLivePortFn.ResolveAutoClientPort(cwd, port, false), false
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

func (lookupLivePortFn PortLookup) ReResolveLiveClientPort(cwd, currentOrigin string) (int, bool) {
	currentPort := originPort(currentOrigin)
	if livePort, ok := lookupLivePortFn(cwd); ok && ValidPort(livePort) {
		if livePort != currentPort {
			return livePort, true
		}
		return 0, false
	}
	if dotPort, ok := readDotVernierPort(cwd); ok && ValidPort(dotPort) && dotPort != currentPort {
		return dotPort, true
	}
	return 0, false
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
	if t.remote {
		expected := strings.TrimSpace(t.expectedProjectID)
		if expected == "" {
			return res, nil
		}
		serverProjectID := strings.TrimSpace(res.Header.Get(HeaderProjectID))
		if serverProjectID == "" {
			return res, nil
		}
		if !strings.EqualFold(expected, serverProjectID) {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			_ = res.Body.Close()
			return nil, fmt.Errorf(
				"%w: ожидался проект %q, но сервер %s обслуживает проект %q (проверьте --project или профиль)",
				ErrProjectIsolationMismatch, expected, t.origin, serverProjectID,
			)
		}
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
	t.once.Do(func() {
		cwd, err := os.Getwd()
		if err != nil {
			return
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
