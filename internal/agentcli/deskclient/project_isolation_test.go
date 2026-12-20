package deskclient_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func CanonicalGitRepoRoot(dir string) (string, bool) { return deskclient.CanonicalGitRepoRoot(dir) }
func RepoRootHash(root string) string                { return deskclient.RepoRootHash(root) }
func LookupLiveRepoPort(dir string) (int, bool)      { return deskclient.LookupLiveRepoPort(dir) }
func ResolveAutoClientPort(cwd string, explicitPort int, portExplicit bool) int {
	return deskclient.PortLookup(deskclient.LookupLiveRepoPort).ResolveAutoClientPort(cwd, explicitPort, portExplicit)
}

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
