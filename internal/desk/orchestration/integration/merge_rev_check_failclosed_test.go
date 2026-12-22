package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func TestVerifyPlanPairRangeFailClosedOnMalformedJSON(t *testing.T) {
	plan := gitcheck.Integration{
		Repo:   "repo-1",
		Target: "main",
		SHA:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
	}{
		{name: "truncated object", raw: json.RawMessage(`{"tasks":[`)},
		{name: "empty payload", raw: json.RawMessage(``)},
		{name: "wrong root type", raw: json.RawMessage(`[]`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyPlanPairRange(t.Context(), gitcheck.Repository{}, tc.raw, plan)
			if err == nil {
				t.Fatalf("verifyPlanPairRange(%q) = nil, want fail-closed error", string(tc.raw))
			}
		})
	}

	if err := verifyPlanPairRange(t.Context(), gitcheck.Repository{}, json.RawMessage(`{"tasks":[]}`), plan); err != nil {
		t.Fatalf("verifyPlanPairRange(valid empty tasks) unexpected error: %v", err)
	}
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(),
		"git",
		append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...,
	)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v failed: %v: %s", dir, args, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out))
}

func setupLocalRepoWithBareRemote(t *testing.T) (localDir, bareDir, headSHA string) {
	t.Helper()
	base := t.TempDir()
	bareDir = filepath.Join(base, "remote.git")
	localDir = filepath.Join(base, "local")
	if err := os.MkdirAll(bareDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(localDir, 0o700); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, bareDir, "init", "--bare")
	runTestGit(t, localDir, "init", "-b", "main")
	runTestGit(t, localDir, "remote", "add", "origin", bareDir)
	if err := os.WriteFile(filepath.Join(localDir, "file.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, localDir, "add", "file.txt")
	runTestGit(t, localDir, "commit", "-m", "init")
	headSHA = runTestGit(t, localDir, "rev-parse", "HEAD")
	return localDir, bareDir, headSHA
}

func TestPushOnMergeIfEnabled(t *testing.T) {
	t.Run("disabled does not push", func(t *testing.T) {
		localDir, bareDir, _ := setupLocalRepoWithBareRemote(t)
		t.Setenv("VRN_GIT_PUSH_ON_MERGE", "")
		t.Setenv("VRN_GIT_REMOTE", "origin")

		if warn := pushOnMergeIfEnabled(t.Context(), localDir, "main"); warn != "" {
			t.Fatalf("unexpected warning when disabled: %q", warn)
		}
		cmd := exec.CommandContext(t.Context(), "git", "-C", bareDir, "rev-parse", "--verify", "refs/heads/main")
		if err := cmd.Run(); err == nil {
			t.Fatal("expected bare remote main ref to remain absent when VRN_GIT_PUSH_ON_MERGE is unset")
		}
	})

	t.Run("enabled pushes target branch to configured remote", func(t *testing.T) {
		localDir, bareDir, headSHA := setupLocalRepoWithBareRemote(t)
		t.Setenv("VRN_GIT_PUSH_ON_MERGE", "1")
		t.Setenv("VRN_GIT_REMOTE", "origin")

		if warn := pushOnMergeIfEnabled(t.Context(), localDir, "main"); warn != "" {
			t.Fatalf("unexpected push warning: %q", warn)
		}
		if got := runTestGit(t, bareDir, "rev-parse", "refs/heads/main"); got != headSHA {
			t.Fatalf("remote main = %s, want %s", got, headSHA)
		}
	})

	t.Run("enabled returns warning on push failure without failing", func(t *testing.T) {
		localDir, _, _ := setupLocalRepoWithBareRemote(t)
		t.Setenv("VRN_GIT_PUSH_ON_MERGE", "1")
		t.Setenv("VRN_GIT_REMOTE", "missing-remote")

		warn := pushOnMergeIfEnabled(t.Context(), localDir, "main")
		if !strings.Contains(warn, "git push missing-remote main") {
			t.Fatalf("warning = %q, want substring %q", warn, "git push missing-remote main")
		}
	})
}
