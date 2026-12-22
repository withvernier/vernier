package merge

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck/gitcmd"
)

func initDivergedAuthorTestRepo(t *testing.T) (Engine, Integration) {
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
			"GIT_AUTHOR_NAME=Seed Author",
			"GIT_AUTHOR_EMAIL=seed@example.com",
			"GIT_COMMITTER_NAME=Seed Author",
			"GIT_COMMITTER_EMAIL=seed@example.com",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "base.txt")
	run("commit", "-m", "base")

	run("checkout", "-b", "feat/author")
	if err := os.WriteFile(filepath.Join(dir, "feat.txt"), []byte("feat\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "feat.txt")
	run("commit", "-m", "feat commit")
	featSHA := run("rev-parse", "HEAD")

	run("checkout", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.txt"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "main.txt")
	run("commit", "-m", "main commit")
	mainSHA := run("rev-parse", "HEAD")
	run("checkout", "--detach", featSHA)

	eng := Engine{Repo: gitcmd.Repo{Key: "repo-author", Path: dir, Branch: "main"}}
	plan := Integration{
		Repo:       eng.Key,
		Target:     "main",
		TargetHead: mainSHA,
		Source:     "feat/author",
		SHA:        featSHA,
		Commits:    []string{featSHA},
		MergeMode:  MergeModeThreeWay,
		CanMerge:   true,
	}
	return eng, plan
}

func TestThreeWayMergeUsesPerUserAuthorAndDeskCommitter(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "Host Env Author")
	t.Setenv("GIT_AUTHOR_EMAIL", "host@example.com")

	eng, plan := initDivergedAuthorTestRepo(t)
	plan.AuthorName = "Alice Engineer"
	plan.AuthorEmail = "alice@example.org"

	if err := eng.MergeThreeWay(t.Context(), plan); err != nil {
		t.Fatalf("MergeThreeWay: %v", err)
	}
	ident, err := eng.Run(t.Context(), "log", "-1", "--format=%an|%ae|%cn|%ce", "main")
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	want := "Alice Engineer|alice@example.org|Vernier Desk|vrn-desk@local"
	if ident != want {
		t.Fatalf("merge commit identity = %q, want %q", ident, want)
	}
}

func TestThreeWayMergeFallbackAuthorAndJSONOmission(t *testing.T) {
	t.Run("default_fallback_when_empty", func(t *testing.T) {
		t.Setenv("GIT_AUTHOR_NAME", "")
		t.Setenv("GIT_AUTHOR_EMAIL", "")

		eng, plan := initDivergedAuthorTestRepo(t)
		if err := eng.MergeThreeWay(t.Context(), plan); err != nil {
			t.Fatalf("MergeThreeWay: %v", err)
		}
		ident, err := eng.Run(t.Context(), "log", "-1", "--format=%an|%ae|%cn|%ce", "main")
		if err != nil {
			t.Fatalf("git log: %v", err)
		}
		want := "Vernier Desk|vrn-desk@local|Vernier Desk|vrn-desk@local"
		if ident != want {
			t.Fatalf("merge commit identity = %q, want %q", ident, want)
		}
	})

	t.Run("env_fallback_when_plan_author_empty", func(t *testing.T) {
		t.Setenv("GIT_AUTHOR_NAME", "Env Operator")
		t.Setenv("GIT_AUTHOR_EMAIL", "env@example.org")

		eng, plan := initDivergedAuthorTestRepo(t)
		if err := eng.MergeThreeWay(t.Context(), plan); err != nil {
			t.Fatalf("MergeThreeWay: %v", err)
		}
		ident, err := eng.Run(t.Context(), "log", "-1", "--format=%an|%ae|%cn|%ce", "main")
		if err != nil {
			t.Fatalf("git log: %v", err)
		}
		want := "Env Operator|env@example.org|Vernier Desk|vrn-desk@local"
		if ident != want {
			t.Fatalf("merge commit identity = %q, want %q", ident, want)
		}
	})

	t.Run("json_omits_author_fields", func(t *testing.T) {
		raw, err := json.Marshal(Integration{
			Repo:        "r",
			Target:      "main",
			SHA:         "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			AuthorName:  "Alice",
			AuthorEmail: "alice@example.org",
		})
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if strings.Contains(string(raw), "Alice") || strings.Contains(string(raw), "AuthorName") || strings.Contains(string(raw), "AuthorEmail") {
			t.Fatalf("Integration JSON must omit AuthorName/AuthorEmail: %s", raw)
		}
	})
}
