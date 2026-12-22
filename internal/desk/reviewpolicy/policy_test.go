package reviewpolicy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBareRepoPolicyGitBlobFailClosedAndSizeLimit(t *testing.T) {
	t.Run("oversized policy blob fails closed without unbounded read", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		workDir := filepath.Join(tmp, "work")
		bareDir := filepath.Join(tmp, "mirror.git")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runPolicyTestGit(t, bareDir, "init", "--bare", "-b", "main")
		runPolicyTestGit(t, workDir, "init", "-b", "main")
		runPolicyTestGit(t, workDir, "remote", "add", "origin", bareDir)

		huge := "version: 1\n# " + strings.Repeat("a", maxPolicyBlobBytes+256) + "\n"
		writePolicyFile(t, workDir, huge)
		runPolicyTestGit(t, workDir, "add", ".vernier/policy.yaml")
		runPolicyTestGit(t, workDir, "commit", "-m", "chore: oversized policy")
		runPolicyTestGit(t, workDir, "push", "-u", "origin", "main")

		pol := LoadRepoPolicy(bareDir)
		if !pol.Invalid || pol.Profile != FailClosedPolicyProfile || !strings.Contains(pol.ParseError, "превышает") {
			t.Fatalf("LoadRepoPolicy(oversized bare) = %+v, want fail-closed size error", pol)
		}
	})

	t.Run("corrupted bare repo fails closed instead of falling back to default", func(t *testing.T) {
		t.Parallel()
		corruptDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(corruptDir, "objects"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(corruptDir, "HEAD"), []byte("corrupt-garbage\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		pol := LoadRepoPolicy(corruptDir)
		if !pol.Invalid || pol.Profile != FailClosedPolicyProfile {
			t.Fatalf("LoadRepoPolicy(corrupt bare) = %+v, want fail-closed", pol)
		}
	})

	t.Run("git exec failure fails closed instead of returning default", func(t *testing.T) {
		tmp := t.TempDir()
		bareDir := filepath.Join(tmp, "mirror.git")
		if err := os.MkdirAll(bareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runPolicyTestGit(t, bareDir, "init", "--bare", "-b", "main")

		t.Setenv("PATH", t.TempDir())
		pol := LoadRepoPolicy(bareDir)
		if !pol.Invalid || pol.Profile != FailClosedPolicyProfile {
			t.Fatalf("LoadRepoPolicy(missing git binary) = %+v, want fail-closed", pol)
		}
	})

	t.Run("valid bare repo without policy file still returns default", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		workDir := filepath.Join(tmp, "work")
		bareDir := filepath.Join(tmp, "mirror.git")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bareDir, 0o755); err != nil {
			t.Fatal(err)
		}
		runPolicyTestGit(t, bareDir, "init", "--bare", "-b", "main")
		runPolicyTestGit(t, workDir, "init", "-b", "main")
		runPolicyTestGit(t, workDir, "remote", "add", "origin", bareDir)
		runPolicyTestGit(t, workDir, "commit", "--allow-empty", "-m", "init without policy")
		runPolicyTestGit(t, workDir, "push", "-u", "origin", "main")

		pol := LoadRepoPolicy(bareDir)
		if pol.Invalid || pol.Profile != DefaultPolicyProfile {
			t.Fatalf("LoadRepoPolicy(commit without policy) = %+v, want default", pol)
		}
	})
}
