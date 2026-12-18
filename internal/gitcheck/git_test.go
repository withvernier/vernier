package gitcheck_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestVerifyProvesAncestryInTargetBranch(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "sample")
	demo, err := gitcheck.Demo(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	base, err := demo.Head(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	tip, err := demo.Head(ctx, "export-csv")
	if err != nil {
		t.Fatal(err)
	}
	if err := demo.CheckCommit(ctx, tip); err != nil {
		t.Fatal(err)
	}
	if head, err := demo.Verify(ctx, tip); err == nil || head != "" {
		t.Fatalf("unmerged result accepted on main: %q, %v", head, err)
	}

	target, err := gitcheck.Open(ctx, path, "export-csv")
	if err != nil {
		t.Fatal(err)
	}
	for _, sha := range []string{base, tip} {
		head, err := target.Verify(ctx, sha)
		if err != nil || head != tip {
			t.Errorf("Verify(%q) = %q, %v, want %q", sha, head, err, tip)
		}
	}
	for _, invalid := range []string{"main", tip[:12], tip + "~1", strings.Repeat("0", 40)} {
		if err := target.CheckCommit(ctx, invalid); err == nil {
			t.Errorf("accepted invalid commit %q", invalid)
		}
	}
	if _, err := gitcheck.Open(ctx, path, "missing"); err == nil {
		t.Error("accepted a missing branch")
	}
	if _, err := gitcheck.Demo(ctx, path); err != nil {
		t.Fatal(err)
	}
	if head, err := demo.Head(ctx, "main"); err != nil || head != base {
		t.Errorf("unexpected main after checks: %q, %v", head, err)
	}
}

func TestDemoPreservesOccupiedDirectory(t *testing.T) {
	path := t.TempDir()
	if _, err := gitcheck.Demo(t.Context(), path); err == nil {
		t.Fatal("accepted occupied directory")
	}
	files, err := os.ReadDir(path)
	if err != nil || len(files) > 0 {
		t.Fatalf("unexpected files: %v, %v", files, err)
	}
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "user.name=Test",
		"-c", "user.email=test@example.invalid",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initTestRepo(t *testing.T, initialBranch string, withCommit bool) string {
	t.Helper()
	dir := t.TempDir()
	runTestGit(t, dir, "init", "--template=", "-b", initialBranch)
	if withCommit {
		runTestGit(t, dir, "commit", "--allow-empty", "-m", "init: test commit")
	}
	return dir
}

func TestOpenAutoDetectsOriginHeadOverMasterAndFeatureBranch(t *testing.T) {
	ctx := t.Context()
	dir := initTestRepo(t, "develop", true)
	runTestGit(t, dir, "branch", "master")
	runTestGit(t, dir, "update-ref", "refs/remotes/origin/develop", "refs/heads/develop")
	runTestGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	runTestGit(t, dir, "switch", "-c", "fix/foo")

	auto, err := gitcheck.Open(ctx, dir, "")
	if err != nil {
		t.Fatalf("Open auto failed: %v", err)
	}
	if auto.Branch != "develop" {
		t.Fatalf("Branch = %q, want %q", auto.Branch, "develop")
	}
	explicit, err := gitcheck.Open(ctx, dir, "develop")
	if err != nil {
		t.Fatalf("Open explicit develop failed: %v", err)
	}
	if auto.Key != explicit.Key {
		t.Fatalf("Key mismatch: auto=%q explicit=%q", auto.Key, explicit.Key)
	}
}

func TestOpenAutoDetectsWellKnownAndCustomBranches(t *testing.T) {
	ctx := t.Context()

	t.Run("master only", func(t *testing.T) {
		dir := initTestRepo(t, "master", true)
		runTestGit(t, dir, "switch", "-c", "feat/work")
		repo, err := gitcheck.Open(ctx, dir, "")
		if err != nil {
			t.Fatalf("Open auto failed: %v", err)
		}
		if repo.Branch != "master" {
			t.Fatalf("Branch = %q, want %q", repo.Branch, "master")
		}
	})

	t.Run("main yields identical key to explicit main", func(t *testing.T) {
		dir := initTestRepo(t, "main", true)
		runTestGit(t, dir, "branch", "develop")
		auto, err := gitcheck.Open(ctx, dir, "   ")
		if err != nil {
			t.Fatalf("Open whitespace auto failed: %v", err)
		}
		explicit, err := gitcheck.Open(ctx, dir, "main")
		if err != nil {
			t.Fatalf("Open explicit main failed: %v", err)
		}
		if auto.Branch != "main" {
			t.Fatalf("Branch = %q, want %q", auto.Branch, "main")
		}
		if auto.Key != explicit.Key {
			t.Fatalf("Key mismatch: auto=%q explicit=%q", auto.Key, explicit.Key)
		}
	})

	t.Run("origin HEAD missing locally falls back to master", func(t *testing.T) {
		dir := initTestRepo(t, "master", true)
		runTestGit(t, dir, "update-ref", "refs/remotes/origin/release", "refs/heads/master")
		runTestGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/release")
		repo, err := gitcheck.Open(ctx, dir, "")
		if err != nil {
			t.Fatalf("Open auto failed: %v", err)
		}
		if repo.Branch != "master" {
			t.Fatalf("Branch = %q, want %q", repo.Branch, "master")
		}
	})

	t.Run("custom checked-out branch trunk", func(t *testing.T) {
		dir := initTestRepo(t, "trunk", true)
		repo, err := gitcheck.Open(ctx, dir, "")
		if err != nil {
			t.Fatalf("Open auto failed: %v", err)
		}
		if repo.Branch != "trunk" {
			t.Fatalf("Branch = %q, want %q", repo.Branch, "trunk")
		}
	})

	t.Run("unborn custom branch before first commit", func(t *testing.T) {
		dir := initTestRepo(t, "trunk", false)
		repo, err := gitcheck.Open(ctx, dir, "")
		if err != nil {
			t.Fatalf("Open auto on unborn repo failed: %v", err)
		}
		if repo.Branch != "trunk" {
			t.Fatalf("Branch = %q, want %q", repo.Branch, "trunk")
		}
	})
}

func TestOpenFailClosedOnMissingOrUndetectableBranch(t *testing.T) {
	ctx := t.Context()

	t.Run("explicit nonexistent branch fails closed", func(t *testing.T) {
		dir := initTestRepo(t, "develop", true)
		_, err := gitcheck.Open(ctx, dir, "nonexistent")
		if err == nil {
			t.Fatal("expected error for nonexistent explicit branch")
		}
		if !strings.Contains(err.Error(), "локальная целевая ветка недоступна") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("detached HEAD without well-known branches fails closed", func(t *testing.T) {
		dir := initTestRepo(t, "trunk", true)
		sha := runTestGit(t, dir, "rev-parse", "HEAD")
		runTestGit(t, dir, "checkout", "--detach", sha)
		_, err := gitcheck.Open(ctx, dir, "")
		if err == nil {
			t.Fatal("expected error when target branch cannot be determined")
		}
		if !strings.Contains(err.Error(), "локальная целевая ветка не определена") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
