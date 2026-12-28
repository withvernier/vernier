package merge

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/schedule"
)

func TestRegenerateDerivedConflictsLegacyAndParallelGuard(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "gen.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "gen.txt")
	git("commit", "-m", "init")
	baseTree := git("rev-parse", "HEAD^{tree}")
	gitDir := filepath.Join(dir, ".git")

	tmpRoot := t.TempDir()
	workDir := filepath.Join(tmpRoot, "work")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	workIdx := filepath.Join(tmpRoot, "init.index")
	if _, err := RunScratchGit(t.Context(), gitDir, workDir, workIdx, "read-tree", baseTree); err != nil {
		t.Fatal(err)
	}
	if _, err := RunScratchGit(t.Context(), gitDir, workDir, workIdx, "checkout-index", "-a", "-f"); err != nil {
		t.Fatal(err)
	}

	// Verify builtin rule rejects missing sqlc.yaml cleanly in parallel mode without deadlock.
	builtinRules := []schedule.DerivedRule{{
		Paths: []string{"internal/desk/dbgen/"},
		Regen: schedule.DerivedSQL,
	}}
	_, err := RegenerateDerivedConflicts(t.Context(), gitDir, workDir, tmpRoot, baseTree, []string{"internal/desk/dbgen/a.go"}, builtinRules, builtinRules, 5*time.Second)
	if err == nil {
		t.Fatal("expected RegenerateDerivedConflicts to fail when sqlc.yaml is missing")
	}

	// Verify legacy path succeeds cleanly.
	legacyRules := []schedule.DerivedRule{{
		Paths: []string{"gen.txt"},
		Regen: "printf 'v2\\n' > gen.txt",
	}}
	tree, err := RegenerateDerivedConflicts(t.Context(), gitDir, workDir, t.TempDir(), baseTree, []string{"gen.txt"}, legacyRules, legacyRules, 5*time.Second)
	if err != nil {
		t.Fatalf("legacy RegenerateDerivedConflicts failed: %v", err)
	}
	if tree == "" || tree == baseTree {
		t.Fatalf("expected updated tree SHA, got %q (base %q)", tree, baseTree)
	}
}
