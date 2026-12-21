package gitcheck

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGitInternalTimeoutPreserved(t *testing.T) {
	repo, _, _ := newDivergenceFixture(t)
	ctx := t.Context()
	before := snapshotRepo(t, repo)
	t.Run("slow Git", func(t *testing.T) {
		prevTimeout := gitCommandTimeout
		gitCommandTimeout = 200 * time.Millisecond
		t.Cleanup(func() { gitCommandTimeout = prevTimeout })
		stubGit(t, "check-ref-format", "exec /bin/sleep 2")
		_, err := repo.directTip(ctx, repo.Branch)
		if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			t.Fatalf("want Git timeout while parent remains active, got err=%v parent=%v", err, ctx.Err())
		}
		result := repo.CheckDivergence(ctx, "", repo.Branch, "")
		if result.Status != DivergenceUnverified || !strings.Contains(result.Reason, "таймаут Git") {
			t.Fatalf("want recognizable Git timeout, got %+v", result)
		}
	})
	assertSnapshotEqual(t, before, snapshotRepo(t, repo))
}

func TestGitBranchFailuresRemainDistinct(t *testing.T) {
	prevTimeout := gitCommandTimeout
	gitCommandTimeout = 20 * time.Second
	t.Cleanup(func() { gitCommandTimeout = prevTimeout })

	repo, _, _ := newDivergenceFixture(t)
	before := snapshotRepo(t, repo)
	for _, test := range []struct {
		name      string
		configure func(*testing.T)
		want      string
		cause     error
	}{
		{
			name: "missing executable",
			configure: func(t *testing.T) {
				t.Setenv("PATH", t.TempDir())
			},
			want: "исполняемый файл Git недоступен", cause: exec.ErrNotFound,
		},
		{
			name: "validator process fails",
			configure: func(t *testing.T) {
				stubGit(t, "check-ref-format", "echo 'private fixture detail' >&2; exit 128")
			},
			want: "сбой процесса Git",
		},
		{
			name: "reference read fails",
			configure: func(t *testing.T) {
				stubGit(t, "for-each-ref", "echo 'private fixture detail' >&2; exit 128")
			},
			want: "не удалось прочитать ссылку",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.configure(t)
			_, err := repo.directTip(t.Context(), repo.Branch)
			if err == nil || !strings.Contains(err.Error(), test.want) ||
				strings.Contains(err.Error(), "некорректное имя") || strings.Contains(err.Error(), "private fixture detail") {
				t.Fatalf("want %q safely reported, got %v", test.want, err)
			}
			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Fatalf("want cause %v, got %v", test.cause, err)
			}
		})
	}
	t.Run("invalid branch", func(t *testing.T) {
		for _, branch := range []string{"HEAD", "-topic", "refs/heads/main", "@", "feature..topic", "feature\x00topic", "@{-1}"} {
			for _, resolve := range []func(context.Context, string) (string, error){repo.directTip, repo.branchHead} {
				if _, err := resolve(t.Context(), branch); err == nil || !strings.Contains(err.Error(), "некорректное имя") {
					t.Fatalf("want invalid branch %q rejected, got %v", branch, err)
				}
			}
		}
	})
	t.Run("cancel while reading ref", func(t *testing.T) {
		stubGit(t, "for-each-ref", "exec /bin/sleep 8")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		timer := time.AfterFunc(100*time.Millisecond, cancel)
		defer timer.Stop()
		_, err := repo.directTip(ctx, repo.Branch)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want cancellation while reading a ref, got %v", err)
		}
	})
	assertSnapshotEqual(t, before, snapshotRepo(t, repo))
}

func TestCheckDivergenceReportsGitProcessFailure(t *testing.T) {
	prevTimeout := gitCommandTimeout
	gitCommandTimeout = 20 * time.Second
	t.Cleanup(func() { gitCommandTimeout = prevTimeout })

	repo, _, _ := newDivergenceFixture(t)
	stubGit(t, "rev-parse", "echo 'private fixture detail' >&2; exit 128")
	result := repo.CheckDivergence(t.Context(), "", repo.Branch, "")
	if result.Status != DivergenceUnverified || !strings.Contains(result.Reason, "сбой процесса Git") ||
		strings.Contains(result.Reason, "private fixture detail") {
		t.Fatalf("want safe Git process failure, got %+v", result)
	}
}

func stubGit(t *testing.T, operation, behavior string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	body := "#!/bin/sh\nfor arg in \"$@\"; do\n" +
		"  if [ \"$arg\" = '" + operation + "' ]; then\n    " + behavior + "\n  fi\n" +
		"done\nexec '" + strings.ReplaceAll(realGit, "'", "'\"'\"'") + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
