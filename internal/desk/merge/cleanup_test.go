package merge

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func runCleanupTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-C", dir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initCleanupTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runCleanupTestGit(t, repo, "init", "-b", "main", "--template=")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("web/node_modules/\n.env\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCleanupTestGit(t, repo, "add", ".gitignore", "README.md")
	runCleanupTestGit(t, repo, "commit", "-m", "init")
	return repo
}

func TestCleanupPinsRejectChangedTipAndProtectNestedPaths(t *testing.T) {
	pins := CleanupPins{"feature": {Branch: "feature", Head: "abc", Path: "/tmp/work"}}
	if got := pins.ForSource("feature", "different", ""); got.Branch != "" {
		t.Fatalf("accepted changed head: %+v", got)
	}
	if got := pins.ForSource("feature", "abc", ""); got.Head != "abc" {
		t.Fatalf("lost pin: %+v", got)
	}
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	if !isCleanupPathProtected(dir, map[string]bool{CanonicalCleanupPath(child): true}) {
		t.Fatal("failed to protect ancestor of active path")
	}
	if isCleanupPathProtected(child, map[string]bool{CanonicalCleanupPath(dir): true}) {
		t.Fatal("unexpected inverse ancestor match")
	}
	if got := CleanupPins(nil).ForSource("feature", "abc", ""); got != (gitcheck.WorktreeEntry{}) {
		t.Fatalf("nil pins accepted: %+v", got)
	}
}

func TestCleanupMergedWorktreeAllowsIgnoredWebNodeModules(t *testing.T) {
	t.Run("removes merged worktree with ignored web/node_modules", func(t *testing.T) {
		repo := initCleanupTestRepo(t)
		wt := filepath.Join(t.TempDir(), "coord-web-1")
		runCleanupTestGit(t, repo, "worktree", "add", "-b", "coord/web-1", wt, "main")
		if err := os.WriteFile(filepath.Join(wt, "feature.txt"), []byte("ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runCleanupTestGit(t, wt, "add", "feature.txt")
		runCleanupTestGit(t, wt, "commit", "-m", "feat: web")
		runCleanupTestGit(t, repo, "merge", "--ff-only", "coord/web-1")

		nmFile := filepath.Join(wt, "web", "node_modules", "pkg", "index.js")
		if err := os.MkdirAll(filepath.Dir(nmFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(nmFile, []byte("module.exports = 1;\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		sha := runCleanupTestGit(t, repo, "rev-parse", "refs/heads/coord/web-1")
		pin := CaptureCleanupPins(t.Context(), repo).ForSource("coord/web-1", sha, "")
		cleanedWT, cleanedBr, warn := CleanupMergedWorktreesWithProtected(t.Context(), repo, "coord/web-1", "main", nil, nil, pin)
		if warn != "" {
			t.Fatalf("unexpected warning: %q", warn)
		}
		if CanonicalCleanupPath(cleanedWT) != CanonicalCleanupPath(wt) || cleanedBr != "coord/web-1" {
			t.Fatalf("got cleanedWT=%q cleanedBr=%q, want %q / coord/web-1", cleanedWT, cleanedBr, wt)
		}
		if _, err := os.Stat(wt); !os.IsNotExist(err) {
			t.Fatalf("expected worktree %s removed, stat err=%v", wt, err)
		}
		if br := runCleanupTestGit(t, repo, "branch", "--list", "coord/web-1"); br != "" {
			t.Fatalf("expected branch coord/web-1 deleted, got %q", br)
		}
	})

	t.Run("preserves merged worktree with other ignored or untracked files", func(t *testing.T) {
		repo := initCleanupTestRepo(t)
		wt := filepath.Join(t.TempDir(), "coord-web-env")
		runCleanupTestGit(t, repo, "worktree", "add", "-b", "coord/web-env", wt, "main")
		if err := os.WriteFile(filepath.Join(wt, "feature.txt"), []byte("ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runCleanupTestGit(t, wt, "add", "feature.txt")
		runCleanupTestGit(t, wt, "commit", "-m", "feat: env")
		runCleanupTestGit(t, repo, "merge", "--ff-only", "coord/web-env")

		nmFile := filepath.Join(wt, "web", "node_modules", "pkg", "index.js")
		if err := os.MkdirAll(filepath.Dir(nmFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(nmFile, []byte("module.exports = 1;\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		sha := runCleanupTestGit(t, repo, "rev-parse", "refs/heads/coord/web-env")
		pin := CaptureCleanupPins(t.Context(), repo).ForSource("coord/web-env", sha, "")
		cleanedWT, cleanedBr, warn := CleanupMergedWorktreesWithProtected(t.Context(), repo, "coord/web-env", "main", nil, nil, pin)
		if cleanedWT != "" || cleanedBr != "" || warn == "" {
			t.Fatalf("expected warning without deletion when .env present, got wt=%q br=%q warn=%q", cleanedWT, cleanedBr, warn)
		}
		if _, err := os.Stat(filepath.Join(wt, ".env")); err != nil {
			t.Fatalf("expected .env preserved, err=%v", err)
		}
	})
}
