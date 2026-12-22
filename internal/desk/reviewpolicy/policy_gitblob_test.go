package reviewpolicy

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func runPolicyTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-C", dir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func TestLoadRepoPolicyAndTaskPrefixGitBlobBareRepo(t *testing.T) {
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

	writePolicyFile(t, workDir, "version: 1\nprofile: strict\nproject:\n  task_prefix: rint\n")
	runPolicyTestGit(t, workDir, "add", ".vernier/policy.yaml")
	runPolicyTestGit(t, workDir, "commit", "-m", "chore: add strict policy")
	runPolicyTestGit(t, workDir, "push", "-u", "origin", "main")

	// Add a second branch with a different prefix.
	runPolicyTestGit(t, workDir, "checkout", "-b", "release")
	writePolicyFile(t, workDir, "version: 1\nprofile: standard\nproject:\n  task_prefix: REL\n")
	runPolicyTestGit(t, workDir, "add", ".vernier/policy.yaml")
	runPolicyTestGit(t, workDir, "commit", "-m", "chore: release policy")
	runPolicyTestGit(t, workDir, "push", "origin", "release")

	// Add a third branch with invalid YAML to confirm fail-closed behavior in bare mirrors.
	runPolicyTestGit(t, workDir, "checkout", "-b", "broken")
	writePolicyFile(t, workDir, "version: 1\nunknown_field: true\n")
	runPolicyTestGit(t, workDir, "add", ".vernier/policy.yaml")
	runPolicyTestGit(t, workDir, "commit", "-m", "chore: broken policy")
	runPolicyTestGit(t, workDir, "push", "origin", "broken")

	// Bare repo has no working tree .vernier/policy.yaml, must fall back to Git blob.
	pol := LoadRepoPolicy(bareDir)
	if pol.Invalid || pol.Profile != StrictPolicyProfile || pol.EffectiveTaskPrefix() != "RINT" {
		t.Fatalf("LoadRepoPolicy(bare) = %+v, want strict/RINT", pol)
	}
	prefix, err := LoadTaskPrefix(bareDir)
	if err != nil || prefix != "RINT" {
		t.Fatalf("LoadTaskPrefix(bare) = (%q, %v), want (RINT, nil)", prefix, err)
	}

	// Explicit branch lookup reads from that branch's blob.
	relPol := LoadRepoPolicyForBranch(bareDir, "release")
	if relPol.Invalid || relPol.Profile != DefaultPolicyProfile || relPol.EffectiveTaskPrefix() != "REL" {
		t.Fatalf("LoadRepoPolicyForBranch(bare, release) = %+v, want standard/REL", relPol)
	}
	relPrefix, err := LoadTaskPrefixForBranch(bareDir, "release")
	if err != nil || relPrefix != "REL" {
		t.Fatalf("LoadTaskPrefixForBranch(bare, release) = (%q, %v), want (REL, nil)", relPrefix, err)
	}

	// Invalid policy in Git blob fails closed.
	brokenPol := LoadRepoPolicyForBranch(bareDir, "broken")
	if !brokenPol.Invalid || brokenPol.Profile != FailClosedPolicyProfile {
		t.Fatalf("LoadRepoPolicyForBranch(bare, broken) = %+v, want fail-closed", brokenPol)
	}
	if _, err := LoadTaskPrefixForBranch(bareDir, "broken"); err == nil {
		t.Fatal("LoadTaskPrefixForBranch(bare, broken) expected error, got nil")
	}

	// Live working tree file takes precedence over committed Git blob.
	runPolicyTestGit(t, workDir, "checkout", "main")
	writePolicyFile(t, workDir, "version: 1\nprofile: standard\nproject:\n  task_prefix: LIVE\n")
	livePol := LoadRepoPolicy(workDir)
	if livePol.Invalid || livePol.Profile != DefaultPolicyProfile || livePol.EffectiveTaskPrefix() != "LIVE" {
		t.Fatalf("LoadRepoPolicy(workDir live override) = %+v, want standard/LIVE", livePol)
	}
	livePrefix, err := LoadTaskPrefix(workDir)
	if err != nil || livePrefix != "LIVE" {
		t.Fatalf("LoadTaskPrefix(workDir live override) = (%q, %v), want (LIVE, nil)", livePrefix, err)
	}

	// Bare repo without .vernier/policy.yaml returns default.
	emptyBare := filepath.Join(tmp, "empty.git")
	if err := os.MkdirAll(emptyBare, 0o755); err != nil {
		t.Fatal(err)
	}
	runPolicyTestGit(t, emptyBare, "init", "--bare", "-b", "main")
	defPol := LoadRepoPolicy(emptyBare)
	if defPol.Invalid || defPol.Profile != DefaultPolicyProfile || defPol.EffectiveTaskPrefix() != "VRN" {
		t.Fatalf("LoadRepoPolicy(emptyBare) = %+v, want default", defPol)
	}
	defPrefix, err := LoadTaskPrefix(emptyBare)
	if err != nil || defPrefix != "VRN" {
		t.Fatalf("LoadTaskPrefix(emptyBare) = (%q, %v), want (VRN, nil)", defPrefix, err)
	}
}
