package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"vernier/internal/gitcheck"
)

func TestPairCheckoutPinsHeadAndScope(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + root, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "--allow-empty", "-m", "base")
	base := git("rev-parse", "HEAD")
	wt := filepath.Join(root, "worker")
	git("worktree", "add", "-b", "child", wt)
	repo := gitcheck.Repository{Key: "repo", Path: root, Branch: "main"}
	sha, _, err := CheckPairCheckout(t.Context(), repo, wt, "child", base, "", "R1", []string{"src/"})
	if err != nil || sha != base {
		t.Fatalf("valid checkout %q %v", sha, err)
	}
	if _, _, err := CheckPairCheckout(t.Context(), repo, wt, "child", base, strings.Repeat("a", 40), "R1", []string{"src/"}); err == nil {
		t.Fatal("accepted different HEAD")
	}
	if _, _, err := CheckPairCheckout(t.Context(), repo, wt, "child", strings.Repeat("b", 40), "", "R1", []string{"src/"}); err == nil {
		t.Fatal("accepted unrelated base")
	}
}
