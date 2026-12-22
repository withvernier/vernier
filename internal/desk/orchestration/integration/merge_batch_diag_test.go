package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestChangedPathsForPlanUsesTrimmedMergeBase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commitFile := func(rel, content, msg string) string {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit("add", "--", rel)
		runGit("commit", "-m", msg)
		return runGit("rev-parse", "HEAD")
	}

	runGit("init", "--template=", "-b", "main")
	base := commitFile("README.md", "base\n", "base")

	// Multi-commit feature branch touching two distinct files across two commits.
	runGit("switch", "-c", "feat/multi", base)
	commitFile("pkg/first.go", "package pkg\n", "first commit")
	tip := commitFile("pkg/second.go", "package pkg\n", "second commit")

	// Advance main with an unrelated file so merge-base(targetHead, tip) != targetHead.
	runGit("switch", "main")
	targetHead := commitFile("main_only.go", "package main\n", "main advance")

	repo := gitcheck.Repository{Key: "repo", Path: dir, Branch: "main"}
	plan := gitcheck.Integration{TargetHead: targetHead, SHA: tip}
	got, err := changedPathsForPlan(t.Context(), repo, targetHead, plan)
	if err != nil {
		t.Fatalf("changedPathsForPlan: %v", err)
	}
	want := []string{"pkg/first.go", "pkg/second.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("changedPathsForPlan = %v, want %v", got, want)
	}
}
