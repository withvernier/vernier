package agentcli

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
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
	raw, err := json.Marshal(runtimePortRecord{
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
	badRaw, _ := json.Marshal(runtimePortRecord{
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
				w.Header().Set(headerRepoHash, repoHash)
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
	cAuto := local(defaultDeskPort)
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
