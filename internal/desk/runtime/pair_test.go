package runtime

import (
	"context"
	"errors"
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

func TestPreparePairStartValidation(t *testing.T) {
	ctx := t.Context()
	resolve := func(string, string) (gitcheck.Repository, bool) { return gitcheck.Repository{}, true }
	secrets := func(context.Context, ...string) error { return nil }
	holder := func(s string, _ bool) (string, error) { return s, nil }
	base := PairStartInput{Project: "repo", Title: "title", Paths: []string{"src/"}}
	for _, tc := range []struct {
		name  string
		input PairStartInput
	}{
		{"missing project", PairStartInput{}},
		{"different repo", PairStartInput{Project: "repo", Repo: "other"}},
		{"missing title", PairStartInput{Project: "repo"}},
		{"missing scope", PairStartInput{Project: "repo", Title: "title"}},
		{"escape", PairStartInput{Project: "repo", Title: "title", Paths: []string{"../outside"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := PreparePairStart(ctx, tc.input, "main", resolve, secrets, holder); err == nil {
				t.Fatal("accepted invalid input")
			}
		})
	}
	denied := errors.New("secret")
	if _, err := PreparePairStart(ctx, base, "main", resolve, func(context.Context, ...string) error { return denied }, holder); !errors.Is(err, denied) {
		t.Fatalf("secret validation: %v", err)
	}
}
