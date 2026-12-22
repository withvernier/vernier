package workflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func runWorkflowTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-C", dir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestIsRemoteOrigin(t *testing.T) {
	t.Parallel()

	localCases := []string{
		"",
		"   ",
		"http://127.0.0.1:8791",
		"https://127.0.0.1:8443",
		"http://localhost:8791",
		"http://LOCALHOST:8791",
		"http://[::1]:8791",
		"http://127.0.0.2:8791",
		"127.0.0.1:8791",
	}
	for _, origin := range localCases {
		if IsRemoteOrigin(origin) {
			t.Errorf("IsRemoteOrigin(%q) = true, want false", origin)
		}
	}

	remoteCases := []string{
		"https://desk.example.com",
		"https://desk.example.com:8443/p/demo",
		"http://10.0.0.5:8791",
		"https://vernier.corp.internal",
		"desk.example.com:443",
	}
	for _, origin := range remoteCases {
		if !IsRemoteOrigin(origin) {
			t.Errorf("IsRemoteOrigin(%q) = false, want true", origin)
		}
	}
}

func TestResolveLocalRepoRootAndInspectLocalCheckout(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}
	repoDir := filepath.Join(tmp, "repo")
	wtDir := filepath.Join(tmp, "wt-feature")
	subDir := filepath.Join(wtDir, "pkg", "sub")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runWorkflowTestGit(t, repoDir, "init", "-b", "main")
	runWorkflowTestGit(t, repoDir, "commit", "--allow-empty", "-m", "init")
	runWorkflowTestGit(t, repoDir, "worktree", "add", "-b", "feat/c1", wtDir, "main")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	serverPath := "/srv/vernier/nonexistent-server-repo.git"

	// Local mode preserves server path verbatim.
	if got := ResolveLocalRepoRoot(serverPath, subDir, false); got != serverPath {
		t.Fatalf("local ResolveLocalRepoRoot = %q, want %q", got, serverPath)
	}

	// Remote mode resolves local worktree root from cwd without touching serverPath.
	if got := ResolveLocalRepoRoot(serverPath, subDir, true); got != wtDir {
		t.Fatalf("remote ResolveLocalRepoRoot = %q, want %q", got, wtDir)
	}

	// InspectLocalCheckout succeeds inside linked worktree subdir without server repo root.
	info, err := InspectLocalCheckout(t.Context(), subDir)
	if err != nil {
		t.Fatalf("InspectLocalCheckout: %v", err)
	}
	if info["root"] != wtDir || info["branch"] != "feat/c1" || info["head"] == "" {
		t.Fatalf("unexpected local checkout info: %+v", info)
	}

	// ResolveStateForRemote rewrites Repos paths without mutating original state.
	st := deskclient.State{
		Project: "proj",
		Repos: map[string]struct{ Path, Branch string }{
			"proj": {Path: serverPath, Branch: "main"},
		},
	}
	rewritten := ResolveStateForRemote(st, subDir, true)
	if rewritten.Repos["proj"].Path != wtDir {
		t.Fatalf("rewritten repo path = %q, want %q", rewritten.Repos["proj"].Path, wtDir)
	}
	if st.Repos["proj"].Path != serverPath {
		t.Fatal("ResolveStateForRemote mutated original state map")
	}
}

func TestNormalizeRelativeWritePaths(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	sub := filepath.Join(root, "internal", "hook")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	got := NormalizeRelativeWritePaths(sub, root, []string{
		"lease.go",
		"./lease_test.go",
		filepath.Join(root, "internal", "desk", "run.go"),
		"../outside.go",
		"/etc/passwd",
	})
	want := []string{
		"internal/hook/lease.go",
		"internal/hook/lease_test.go",
		"internal/desk/run.go",
		"../outside.go",
		"/etc/passwd",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
