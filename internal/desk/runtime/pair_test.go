package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

func TestPairScopeDirectoryAndExactFile(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "desk"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := pairScope(root, []string{"desk", "desk/", "file", "future", "new/"})
	if err != nil || !slices.Equal(got, []string{"desk/", "file", "future", "new/"}) {
		t.Fatalf("scope %q: %v", got, err)
	}
	if err := gitcheck.CheckWritePaths(root, got, []string{"desk/sub/code.go", "file", "future", "new/code.go"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"desk2/code.go", "future/sub.go", "file/other"} {
		if gitcheck.CheckWritePaths(root, got, []string{name}) == nil {
			t.Fatalf("scope widened to %q", name)
		}
	}
	if err := os.Symlink("desk", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alias", "alias/", "alias/sub", "file/"} {
		if _, err := pairScope(root, []string{name}); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
}
