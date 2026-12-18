package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestCLITestGuard_CommitsAndWorktree(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, raw)
		}
		return strings.TrimSpace(string(raw))
	}

	git("init", "-b", "main", "--template=")
	testPath := filepath.Join(dir, "math_test.go")
	baseSrc := `package mathpkg

import "testing"

func TestAdd(t *testing.T) {
	t.Fatal("add")
}

func TestSub(t *testing.T) {
	t.Error("1")
	t.Error("2")
}
`
	if err := os.WriteFile(testPath, []byte(baseSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "math_test.go")
	git("commit", "-m", "baseline")
	baseSHA := git("rev-parse", "HEAD")

	// 1. Clean commit with new test passes.
	cleanSrc := baseSrc + `
func TestMul(t *testing.T) {
	t.Fatal("mul")
}
`
	if err := os.WriteFile(testPath, []byte(cleanSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "math_test.go")
	git("commit", "-m", "add TestMul")
	cleanSHA := git("rev-parse", "HEAD")

	var out bytes.Buffer
	if err := run(t.Context(), []string{"test-guard", "-dir", dir, "-base", baseSHA, "-head", cleanSHA}, nil, &out); err != nil {
		t.Fatalf("expected clean commit to pass, got err=%v out=%s", err, out.String())
	}
	var cleanReport gitcheck.TestWeakeningReport
	if err := json.Unmarshal(out.Bytes(), &cleanReport); err != nil {
		t.Fatalf("unmarshal clean report: %v", err)
	}
	if !cleanReport.Passed || cleanReport.BaseSHA != baseSHA || cleanReport.HeadSHA != cleanSHA || len(cleanReport.Findings) != 0 || len(cleanReport.Digest) != 64 {
		t.Fatalf("unexpected clean report: %+v", cleanReport)
	}

	// 2. Weakened commit fails with non-zero error while still emitting JSON to stdout.
	weakSrc := `package mathpkg

import "testing"

func TestSub(t *testing.T) {
	t.Skip("skip sub")
	t.Error("1")
}
`
	if err := os.WriteFile(testPath, []byte(weakSrc), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "math_test.go")
	git("commit", "-m", "weaken tests")
	weakSHA := git("rev-parse", "HEAD")

	out.Reset()
	err := run(t.Context(), []string{"test-guard", "-dir", dir, "-base", baseSHA, "-head", weakSHA}, nil, &out)
	if err == nil {
		t.Fatalf("expected error on weakened commit, got nil; out=%s", out.String())
	}
	var weakReport gitcheck.TestWeakeningReport
	if decErr := json.Unmarshal(out.Bytes(), &weakReport); decErr != nil {
		t.Fatalf("expected JSON report on stdout even when failing: %v (raw=%q)", decErr, out.String())
	}
	if weakReport.Passed || len(weakReport.Findings) != 3 || !strings.Contains(err.Error(), "test-guard:"+weakReport.Digest) {
		t.Fatalf("unexpected weak report/err: report=%+v err=%v", weakReport, err)
	}

	// 3. Worktree mode detects uncommitted weakening against HEAD (Stop-hook flow).
	assertTestGuardWorktreeAndInvalidFlags(t, git, cleanSHA, dir, testPath, weakSrc, baseSHA)
}

func assertTestGuardWorktreeAndInvalidFlags(t *testing.T, git func(args ...string) string, cleanSHA, dir, testPath, weakSrc, baseSHA string) {
	t.Helper()
	git("reset", "--hard", cleanSHA)
	var out bytes.Buffer
	if err := run(t.Context(), []string{"test-guard", "-dir", dir, "-worktree"}, nil, &out); err != nil {
		t.Fatalf("expected clean worktree to pass, got %v (out=%s)", err, out.String())
	}

	// Add uncommitted t.Skip without committing.
	if err := os.WriteFile(testPath, []byte(weakSrc), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := run(t.Context(), []string{"test-guard", "-dir", dir, "-worktree", "-base", baseSHA}, nil, &out)
	if err == nil {
		t.Fatalf("expected worktree test-guard error, got nil; out=%s", out.String())
	}
	var wtReport gitcheck.TestWeakeningReport
	if decErr := json.Unmarshal(out.Bytes(), &wtReport); decErr != nil {
		t.Fatalf("unmarshal worktree report: %v (raw=%q)", decErr, out.String())
	}
	if wtReport.Passed || wtReport.HeadSHA != "worktree" || len(wtReport.Findings) != 3 {
		t.Fatalf("unexpected worktree report: %+v", wtReport)
	}

	// 4. Invalid flag combinations fail without printing JSON.
	for _, badArgs := range [][]string{
		{"test-guard", "-dir", dir, "-base", baseSHA, "-head", cleanSHA, "-worktree"},
		{"test-guard", "-dir", dir, "-head", cleanSHA},
		{"test-guard", "-dir", dir, "extra"},
		{"test-guard", "-dir", t.TempDir()},
	} {
		out.Reset()
		if err := run(t.Context(), badArgs, nil, &out); err == nil || out.Len() != 0 {
			t.Fatalf("args %v: expected error with empty stdout, got err=%v out=%q", badArgs, err, out.String())
		}
	}
}
