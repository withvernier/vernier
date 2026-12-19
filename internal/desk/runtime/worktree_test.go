package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestRunnerWorktreeLifecycle(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = RunnerGitEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-m", "base")
	head := git("rev-parse", "HEAD")
	repo := gitcheck.Repository{Key: "repo", Path: root, Branch: "main"}
	wt, branch, sha, err := CreateRunnerWorktree(t.Context(), repo, "VRN-7", "R1", "codex")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { CleanupRunnerWorktree(root, wt, branch) })
	if sha != head || !strings.HasPrefix(branch, "runner/vrn-7-r1-codex-") {
		t.Fatalf("wrong branch or base %q %q", branch, sha)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatal(err)
	}
	CleanupRunnerWorktree(root, wt, branch)
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists: %v", err)
	}
	if strings.Contains(git("branch", "--list"), branch) {
		t.Fatalf("branch still exists: %s", branch)
	}
	if git("rev-parse", "main") != head {
		t.Fatal("main changed")
	}
}

func TestPathsTouchWebUI(t *testing.T) {
	for _, path := range []string{"web", "./web/src/app.ts", "internal/desk/ui/dist/x"} {
		if !PathsTouchWebUI([]string{path}) {
			t.Errorf("missed %s", path)
		}
	}
	for _, path := range []string{"web-other", "internal/desk/ui-other", "docs/x"} {
		if PathsTouchWebUI([]string{path}) {
			t.Errorf("accepted %s", path)
		}
	}
}
