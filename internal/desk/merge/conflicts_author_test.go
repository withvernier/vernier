package merge

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

func initDerivedAuthorRepo(t *testing.T) (gitcheck.Repository, string, gitcheck.Integration) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + dir,
			"LC_ALL=C",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=Seed",
			"GIT_AUTHOR_EMAIL=seed@example.com",
			"GIT_COMMITTER_NAME=Seed",
			"GIT_COMMITTER_EMAIL=seed@example.com",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "init")
	run("checkout", "-b", "feat/derived")
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "b.txt")
	run("commit", "-m", "feat")
	featSHA := run("rev-parse", "HEAD")

	run("checkout", "main")
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "c.txt")
	run("commit", "-m", "main")
	mainSHA := run("rev-parse", "HEAD")
	treeOID := run("rev-parse", "HEAD^{tree}")

	repo := gitcheck.Repository{Key: "repo-derived", Path: dir, Branch: "main"}
	plan := gitcheck.Integration{
		Repo:       repo.Key,
		Target:     "main",
		TargetHead: mainSHA,
		Source:     "feat/derived",
		SHA:        featSHA,
	}
	return repo, treeOID, plan
}

func TestCreateDerivedMergeCommitPerUserAuthorAndFallback(t *testing.T) {
	t.Run("explicit_actor_author", func(t *testing.T) {
		t.Setenv("GIT_AUTHOR_NAME", "Host Env")
		t.Setenv("GIT_AUTHOR_EMAIL", "host@example.com")

		repo, treeOID, plan := initDerivedAuthorRepo(t)
		plan.AuthorName = "Bob Reviewer"
		plan.AuthorEmail = "bob@example.org"

		sha, err := createDerivedMergeCommit(t.Context(), repo, treeOID, plan)
		if err != nil {
			t.Fatalf("createDerivedMergeCommit: %v", err)
		}
		out, err := exec.CommandContext(t.Context(), "git", "-C", repo.Path, "log", "-1", "--format=%an|%ae|%cn|%ce", sha).Output()
		if err != nil {
			t.Fatalf("git log: %v", err)
		}
		want := "Bob Reviewer|bob@example.org|Vernier Desk|vrn-desk@local"
		if got := strings.TrimSpace(string(out)); got != want {
			t.Fatalf("derived merge identity = %q, want %q", got, want)
		}
	})

	t.Run("default_fallback", func(t *testing.T) {
		t.Setenv("GIT_AUTHOR_NAME", "")
		t.Setenv("GIT_AUTHOR_EMAIL", "")

		repo, treeOID, plan := initDerivedAuthorRepo(t)
		sha, err := createDerivedMergeCommit(t.Context(), repo, treeOID, plan)
		if err != nil {
			t.Fatalf("createDerivedMergeCommit: %v", err)
		}
		out, err := exec.CommandContext(t.Context(), "git", "-C", repo.Path, "log", "-1", "--format=%an|%ae|%cn|%ce", sha).Output()
		if err != nil {
			t.Fatalf("git log: %v", err)
		}
		want := "Vernier Desk|vrn-desk@local|Vernier Desk|vrn-desk@local"
		if got := strings.TrimSpace(string(out)); got != want {
			t.Fatalf("derived merge identity = %q, want %q", got, want)
		}
	})
}
