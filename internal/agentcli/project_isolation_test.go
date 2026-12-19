package agentcli

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
)

func initIsolationGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "--template=", "-b", "main")
	run("commit", "--allow-empty", "-m", "test: baseline")
	return repo
}

func writeTestRuntimePortFile(t *testing.T, portsDir, canonicalRoot string, port, pid int) {
	t.Helper()
	if err := os.MkdirAll(portsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hash := RepoRootHash(canonicalRoot)
	raw, err := json.Marshal(deskclient.RuntimePortRecord{
		Repo:     canonicalRoot,
		RepoHash: hash,
		Port:     port,
		PID:      pid,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(portsDir, hash[:16]+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func deadProcessPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start true: %v", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait true: %v", err)
	}
	return pid
}

func TestProjectIsolationCanonicalRootAndLookup(t *testing.T) {
	repo := initIsolationGitRepo(t)
	subDir := filepath.Join(repo, "internal", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(repo, ".worktrees", "wt-1")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat/wt-1", wtDir, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	nonGit := t.TempDir()

	rootMain, okMain := CanonicalGitRepoRoot(repo)
	rootSub, okSub := CanonicalGitRepoRoot(subDir)
	rootWT, okWT := CanonicalGitRepoRoot(wtDir)
	if !okMain || !okSub || !okWT {
		t.Fatalf("expected git roots: main=%v sub=%v wt=%v", okMain, okSub, okWT)
	}
	if rootSub != rootMain || rootWT != rootMain {
		t.Fatalf("canonical roots mismatch: main=%q sub=%q wt=%q", rootMain, rootSub, rootWT)
	}
	if _, ok := CanonicalGitRepoRoot(nonGit); ok {
		t.Fatal("expected non-git dir to return ok=false")
	}

	portsDir := filepath.Join(t.TempDir(), "ports")
	t.Setenv("VRN_RUNTIME_PORTS_DIR", portsDir)

	// Live PID resolves from main repo, subdirectory, and worktree.
	writeTestRuntimePortFile(t, portsDir, rootMain, 8795, os.Getpid())
	for label, dir := range map[string]string{"main": repo, "sub": subDir, "wt": wtDir} {
		gotPort, ok := LookupLiveRepoPort(dir)
		if !ok || gotPort != 8795 {
			t.Fatalf("LookupLiveRepoPort(%s) = (%d, %v), want (8795, true)", label, gotPort, ok)
		}
	}

	// Stale (dead) PID is ignored.
	writeTestRuntimePortFile(t, portsDir, rootMain, 8795, deadProcessPID(t))
	if gotPort, ok := LookupLiveRepoPort(repo); ok || gotPort != 0 {
		t.Fatalf("stale PID must be ignored, got (%d, %v)", gotPort, ok)
	}

	// Hash mismatch inside file is ignored.
	hash := RepoRootHash(rootMain)
	badRaw, _ := json.Marshal(deskclient.RuntimePortRecord{
		Repo:     rootMain,
		RepoHash: strings.Repeat("0", 64),
		Port:     8795,
		PID:      os.Getpid(),
	})
	if err := os.WriteFile(filepath.Join(portsDir, hash[:16]+".json"), badRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if gotPort, ok := LookupLiveRepoPort(repo); ok || gotPort != 0 {
		t.Fatalf("hash mismatch must be ignored, got (%d, %v)", gotPort, ok)
	}
}

func TestProjectIsolationResolveAutoClientPortPriority(t *testing.T) {
	repo := initIsolationGitRepo(t)
	wtDir := filepath.Join(repo, ".worktrees", "wt-prio")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat/wt-prio", wtDir, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	rootMain, ok := CanonicalGitRepoRoot(repo)
	if !ok {
		t.Fatal("expected canonical root")
	}

	portsDir := filepath.Join(t.TempDir(), "ports")
	t.Setenv("VRN_RUNTIME_PORTS_DIR", portsDir)
	t.Setenv("VRN_PORT", "")

	// 5. Fallback 8791 when nothing is configured.
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 8791 {
		t.Fatalf("fallback port = %d, want 8791", got)
	}

	// 4. Live runtime registry overrides fallback.
	writeTestRuntimePortFile(t, portsDir, rootMain, 8794, os.Getpid())
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 8794 {
		t.Fatalf("runtime registry port = %d, want 8794", got)
	}

	// 3. .vernier/port in main repo overrides runtime registry (even from worktree).
	if err := os.MkdirAll(filepath.Join(repo, ".vernier"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".vernier", "port"), []byte("8793\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 8793 {
		t.Fatalf(".vernier/port = %d, want 8793", got)
	}

	// 2. VRN_PORT overrides .vernier/port and runtime registry.
	t.Setenv("VRN_PORT", "8792")
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 8792 {
		t.Fatalf("VRN_PORT = %d, want 8792", got)
	}

	// 1. Explicit -port overrides VRN_PORT, .vernier/port, and runtime registry.
	if got := ResolveAutoClientPort(wtDir, 8799, true); got != 8799 {
		t.Fatalf("explicit -port = %d, want 8799", got)
	}
}

func TestProjectIsolationAutoRouteAndFailClosedBarrier(t *testing.T) {
	repoA := initIsolationGitRepo(t)
	repoB := initIsolationGitRepo(t)
	wtB := filepath.Join(repoB, ".worktrees", "wt-b")
	cmd := exec.Command("git", "-C", repoB, "worktree", "add", "-b", "feat/wt-b", wtB, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}

	rootA, ok := CanonicalGitRepoRoot(repoA)
	if !ok {
		t.Fatal("rootA")
	}
	rootB, ok := CanonicalGitRepoRoot(repoB)
	if !ok {
		t.Fatal("rootB")
	}
	hashA := RepoRootHash(rootA)
	hashB := RepoRootHash(rootB)

	newMockDesk := func(project, repoHash string, rev int64) (*httptest.Server, int) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if repoHash != "" {
				w.Header().Set(deskclient.HeaderRepoHash, repoHash)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": project,
				"data":    map[string]any{"rev": rev, "tasks": []any{}, "letters": []any{}},
				"merges":  []any{},
				"repos":   map[string]any{},
			})
		}))
		t.Cleanup(srv.Close)
		portStr := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")
		port, err := strconv.Atoi(portStr)
		if err != nil {
			t.Fatalf("parse port %q: %v", srv.URL, err)
		}
		return srv, port
	}

	_, portA := newMockDesk("proj-a", hashA, 11)
	_, portB := newMockDesk("proj-b", hashB, 22)
	_, portDemo := newMockDesk("", "", 33)

	portsDir := filepath.Join(t.TempDir(), "ports")
	t.Setenv("VRN_RUNTIME_PORTS_DIR", portsDir)
	t.Setenv("VRN_PORT", "")
	writeTestRuntimePortFile(t, portsDir, rootB, portB, os.Getpid())

	// 1. From repo B worktree without VRN_PORT, local(8791) auto-routes to port B and succeeds.
	t.Chdir(wtB)
	cAuto := local(ops.DefaultDeskPort)
	t.Cleanup(cAuto.http.CloseIdleConnections)
	st, err := cAuto.read(t.Context())
	if err != nil {
		t.Fatalf("auto-routed repo B request failed: %v", err)
	}
	if st.Project != "proj-b" || st.Data.Rev != 22 {
		t.Fatalf("unexpected auto-routed state: project=%q rev=%d", st.Project, st.Data.Rev)
	}

	// 2. From repo B worktree pointing explicitly at repo A's Desk -> FAIL CLOSED!
	cWrong := local(portA)
	t.Cleanup(cWrong.http.CloseIdleConnections)
	_, err = cWrong.read(t.Context())
	if err == nil {
		t.Fatal("expected fail-closed project isolation error when contacting repo A from repo B")
	}
	if !errors.Is(err, ErrProjectIsolationMismatch) {
		t.Fatalf("expected ErrProjectIsolationMismatch, got: %v", err)
	}
	wantSubstr := "ошибка изоляции проектов: текущий git-репозиторий не совпадает с vrn-desk на http://127.0.0.1:" + strconv.Itoa(portA)
	if !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("unexpected error message %q, want substring %q", err.Error(), wantSubstr)
	}

	// 3. Server without X-VRN-Repo-Hash (demo mode / legacy mock) is not blocked.
	cDemo := local(portDemo)
	t.Cleanup(cDemo.http.CloseIdleConnections)
	stDemo, err := cDemo.read(t.Context())
	if err != nil || stDemo.Data.Rev != 33 {
		t.Fatalf("demo mode request failed: rev=%d err=%v", stDemo.Data.Rev, err)
	}

	// 4. Outside any git repo, X-VRN-Repo-Hash check is skipped.
	t.Chdir(t.TempDir())
	cOutside := local(portA)
	t.Cleanup(cOutside.http.CloseIdleConnections)
	stOutside, err := cOutside.read(t.Context())
	if err != nil || stOutside.Project != "proj-a" {
		t.Fatalf("non-git cwd request failed: project=%q err=%v", stOutside.Project, err)
	}
}

func deadLocalPort(t *testing.T) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	port := testServerPort(t, srv)
	srv.Close()
	return port
}

func TestPortAutoReResolveOnConnectionRefused(t *testing.T) {
	origLookup := lookupLivePortFn
	origBackoffs := portRetryBackoffs
	t.Cleanup(func() {
		lookupLivePortFn = origLookup
		portRetryBackoffs = origBackoffs
	})
	portRetryBackoffs = []time.Duration{15 * time.Millisecond, 30 * time.Millisecond}

	t.Setenv("VRN_PORT", "")
	t.Chdir(t.TempDir())

	deadPort := deadLocalPort(t)
	var gotBody atomic.Value
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "proj-relocated",
				"data":    map[string]any{"rev": 42, "tasks": []any{}, "letters": []any{}},
				"merges":  []any{},
				"repos":   map[string]any{},
			})
		case "/api/action":
			raw, _ := io.ReadAll(r.Body)
			gotBody.Store(string(raw))
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srvB.Close)
	livePortB := testServerPort(t, srvB)

	// 1. GET /api/state hits dead port initially, then re-resolves to livePortB on retry.
	var lookups atomic.Int32
	lookupLivePortFn = func(string) (int, bool) {
		n := lookups.Add(1)
		if n == 1 {
			return deadPort, true
		}
		return livePortB, true
	}

	c := local(ops.DefaultDeskPort)
	t.Cleanup(func() {
		c.http.CloseIdleConnections()
		c.stream.CloseIdleConnections()
	})
	if !c.autoPort {
		t.Fatal("expected autoPort=true for unpinned default client")
	}
	st, err := c.read(t.Context())
	if err != nil {
		t.Fatalf("expected auto re-resolve to succeed on port %d, got err: %v", livePortB, err)
	}
	if st.Project != "proj-relocated" || st.Data.Rev != 42 {
		t.Fatalf("unexpected state after port switch: project=%q rev=%d", st.Project, st.Data.Rev)
	}
	wantOrigin := "http://127.0.0.1:" + strconv.Itoa(livePortB)
	if c.origin != wantOrigin {
		t.Fatalf("client origin = %q, want %q", c.origin, wantOrigin)
	}

	// 2. POST /api/action preserves JSON body across connection-refused retry when port moves again.
	deadPort2 := deadLocalPort(t)
	lookups.Store(0)
	lookupLivePortFn = func(string) (int, bool) {
		n := lookups.Add(1)
		if n <= 2 {
			return deadPort2, true
		}
		return livePortB, true
	}
	cPost := local(ops.DefaultDeskPort)
	t.Cleanup(func() {
		cPost.http.CloseIdleConnections()
		cPost.stream.CloseIdleConnections()
	})
	payload := []byte(`{"action":"ping","rev":42}`)
	var reply map[string]any
	if err := cPost.exchange(t.Context(), payload, &reply); err != nil {
		t.Fatalf("POST retry after port switch failed: %v", err)
	}
	if got, _ := gotBody.Load().(string); got != string(payload) {
		t.Fatalf("POST body after retry = %q, want %q", got, string(payload))
	}
}

func TestPortPinnedDoesNotSwitchOnConnectionRefused(t *testing.T) {
	origLookup := lookupLivePortFn
	origBackoffs := portRetryBackoffs
	t.Cleanup(func() {
		lookupLivePortFn = origLookup
		portRetryBackoffs = origBackoffs
	})
	portRetryBackoffs = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}

	t.Chdir(t.TempDir())
	deadPort := deadLocalPort(t)

	var hitsB atomic.Int32
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "proj-b",
			"data":    map[string]any{"rev": 9, "tasks": []any{}, "letters": []any{}},
		})
	}))
	t.Cleanup(srvB.Close)
	livePortB := testServerPort(t, srvB)

	lookupLivePortFn = func(string) (int, bool) {
		return livePortB, true
	}

	// Case 1: explicit non-default port via local(deadPort).
	t.Setenv("VRN_PORT", "")
	cExplicit := local(deadPort)
	t.Cleanup(cExplicit.http.CloseIdleConnections)
	if cExplicit.autoPort {
		t.Fatal("expected autoPort=false for explicit port")
	}
	if _, err := cExplicit.read(t.Context()); err == nil || !deskclient.IsConnectionRefused(err) {
		t.Fatalf("expected connection refused for pinned port, got: %v", err)
	}
	if hitsB.Load() != 0 {
		t.Fatalf("pinned client must not contact alternate port B, got %d hits", hitsB.Load())
	}

	// Case 2: VRN_PORT env var pins port even when local(ops.DefaultDeskPort) is called.
	t.Setenv("VRN_PORT", strconv.Itoa(deadPort))
	cEnv := local(ops.DefaultDeskPort)
	t.Cleanup(cEnv.http.CloseIdleConnections)
	if cEnv.autoPort {
		t.Fatal("expected autoPort=false when VRN_PORT is set")
	}
	if _, err := cEnv.read(t.Context()); err == nil || !deskclient.IsConnectionRefused(err) {
		t.Fatalf("expected connection refused for VRN_PORT pinned client, got: %v", err)
	}
	if hitsB.Load() != 0 {
		t.Fatalf("VRN_PORT pinned client must not contact alternate port B, got %d hits", hitsB.Load())
	}
}

func TestLocalClientPinsExplicitDefaultPort(t *testing.T) {
	t.Setenv("VRN_PORT", "18793")
	pinned := LocalClient(deskclient.DefaultPort)
	if pinned.autoPort || pinned.Origin() != "http://127.0.0.1:"+strconv.Itoa(deskclient.DefaultPort) {
		t.Fatalf("explicit port overridden: %s", pinned.Origin())
	}
	if got := local(deskclient.DefaultPort).Origin(); got != "http://127.0.0.1:18793" {
		t.Fatalf("automatic CLI lookup ignored VRN_PORT: %s", got)
	}
}
