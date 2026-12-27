package merge

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/gitcheck/gitcmd"
)

func initIgnoredOverwriteTestRepo(t *testing.T) (Engine, Integration, string, string) {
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
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".vrn/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".gitignore")
	run("commit", "-m", "ignore .vrn")
	mainSHA := run("rev-parse", "HEAD")

	run("checkout", "-b", "feat/checks")
	vrnDir := filepath.Join(dir, ".vrn")
	if err := os.MkdirAll(vrnDir, 0o755); err != nil {
		t.Fatal(err)
	}
	checksPath := filepath.Join(vrnDir, "checks.json")
	if err := os.WriteFile(checksPath, []byte(`{"from":"branch"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-f", ".vrn/checks.json")
	run("commit", "-m", "track .vrn/checks.json")
	featSHA := run("rev-parse", "HEAD")

	run("checkout", "main")
	if err := os.MkdirAll(vrnDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localContent := `{"local":true}` + "\n"
	if err := os.WriteFile(checksPath, []byte(localContent), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := Engine{Repo: gitcmd.Repo{Key: "repo-overwrite-diag", Path: dir, Branch: "main"}}
	plan := Integration{
		Repo:           eng.Key,
		Target:         "main",
		TargetHead:     mainSHA,
		Source:         "feat/checks",
		SHA:            featSHA,
		UpdateCheckout: true,
	}
	return eng, plan, checksPath, localContent
}

func TestUpdateCheckoutOverwriteDiagnostic(t *testing.T) {
	t.Run("ignored_untracked_file_in_real_repo", func(t *testing.T) {
		eng, plan, checksPath, localContent := initIgnoredOverwriteTestRepo(t)
		err := eng.updateCheckout(t.Context(), plan, plan.SHA)
		if err == nil {
			t.Fatal("expected updateCheckout to fail when ignored untracked file would be overwritten")
		}
		msg := err.Error()
		if !strings.Contains(msg, "Git отклонил обновление рабочей копии") {
			t.Fatalf("error must preserve base prefix, got: %q", msg)
		}
		if !strings.Contains(msg, ".vrn/checks.json") {
			t.Fatalf("error must name conflicting ignored file .vrn/checks.json, got: %q", msg)
		}
		gotLocal, readErr := os.ReadFile(checksPath)
		if readErr != nil || string(gotLocal) != localContent {
			t.Fatalf("local ignored file must remain untouched, got %q (err=%v)", string(gotLocal), readErr)
		}
		if head, headErr := eng.Run(t.Context(), "rev-parse", "HEAD"); headErr != nil || head != plan.TargetHead {
			t.Fatalf("HEAD moved on failed updateCheckout: got %q (err=%v), want %s", head, headErr, plan.TargetHead)
		}
	})

	t.Run("format_seven_paths_preview_limit", func(t *testing.T) {
		raw := strings.Join([]string{
			"error: The following untracked working tree files would be overwritten by merge:",
			"\t.vrn/checks.json",
			"\ta/one.txt",
			"\tb/two.txt",
			"\tc/three.txt",
			"\td/four.txt",
			"\te/five.txt",
			"\tf/six.txt",
			"Please move or remove them before you merge.",
			"Aborting",
		}, "\n")
		err := FormatUpdateCheckoutError([]byte(raw))
		if err == nil {
			t.Fatal("expected non-nil error")
		}
		want := "Git отклонил обновление рабочей копии: локальные файлы будут перезаписаны (.vrn/checks.json, a/one.txt, b/two.txt, c/three.txt, d/four.txt и ещё 2). Удалите или перенесите их и повторите слияние"
		if err.Error() != want {
			t.Fatalf("FormatUpdateCheckoutError =\n  %q\nwant:\n  %q", err.Error(), want)
		}
	})

	t.Run("format_checkout_overwrite_header", func(t *testing.T) {
		raw := "error: The following untracked working tree files would be overwritten by checkout:\r\n\t.vrn/state.json\r\nPlease move or remove them before you switch branches.\r\nAborting\r\n"
		err := FormatUpdateCheckoutError([]byte(raw))
		msg := err.Error()
		if !strings.Contains(msg, "Git отклонил обновление рабочей копии") || !strings.Contains(msg, ".vrn/state.json") {
			t.Fatalf("unexpected error: %q", msg)
		}
	})

	t.Run("format_local_changes_overwrite", func(t *testing.T) {
		raw := strings.Join([]string{
			"error: Your local changes to the following files would be overwritten by merge:",
			"\tinternal/app/config.go",
			"\tinternal/app/server.go",
			"Please commit your changes or stash them before you merge.",
			"Aborting",
		}, "\n")
		err := FormatUpdateCheckoutError([]byte(raw))
		msg := err.Error()
		if !strings.Contains(msg, "Git отклонил обновление рабочей копии") {
			t.Fatalf("error must preserve base prefix, got: %q", msg)
		}
		if !strings.Contains(msg, "internal/app/config.go") || !strings.Contains(msg, "internal/app/server.go") {
			t.Fatalf("error must list local changed files, got: %q", msg)
		}
	})

	t.Run("format_fallback_on_empty_or_hook_stderr", func(t *testing.T) {
		cases := []struct {
			name string
			out  string
		}{
			{name: "empty", out: ""},
			{name: "whitespace", out: "  \n\t\n"},
			{name: "hook_failure", out: "error: pre-merge-commit hook failed\nsecret_token=/Users/alice/.secret\nAborting\n"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := FormatUpdateCheckoutError([]byte(tc.out))
				if err.Error() != defaultUpdateCheckoutErrMsg {
					t.Fatalf("got %q, want %q", err.Error(), defaultUpdateCheckoutErrMsg)
				}
				if strings.Contains(err.Error(), "secret_token") {
					t.Fatalf("fallback leaked raw stderr: %q", err.Error())
				}
			})
		}
	})
}
