package ops_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/ops"
)

type object = deskclient.Object
type InitOptions = ops.InitOptions

func RunInit(ctx context.Context, startDir string, opts InitOptions) (object, error) {
	return ops.RunInit(ctx, startDir, opts)
}

func runInit(ctx context.Context, startDir string, dryRun, localOnly, gitHooks bool) (object, error) {
	return ops.RunInit(ctx, startDir, ops.InitOptions{
		DryRun:    dryRun,
		LocalOnly: localOnly,
		GitHooks:  gitHooks,
	})
}

func ResolveProjectPort(repoDir string, explicitPort int, portFlagSet bool) int {
	return ops.ResolveProjectPort(repoDir, explicitPort, portFlagSet)
}

func initTestGitRepoBranch(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		dir = resolved
	}
	gitExec := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "LC_ALL=C",
			"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
	}
	gitExec("init", "--template=", "-b", branch)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec("add", ".")
	gitExec("commit", "-q", "-m", "init")
	return dir
}
