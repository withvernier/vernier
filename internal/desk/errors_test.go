package desk

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/deskkit"
	deskmerge "vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
	gitmerge "vernier/internal/gitcheck/merge"
)

func initSentinelTestGitRepo(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", dir,
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
			"-c", "user.name=Test",
			"-c", "user.email=test@example.invalid",
		}, args...)...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.Getenv("HOME"),
			"LC_ALL=C",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "--template=", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")
	return dir, runGit
}

func TestErrDataDirProjectMismatch(t *testing.T) {
	if ErrDataDirProjectMismatch == nil || ErrDataDirProjectMismatch.Error() == "" {
		t.Fatal("ErrDataDirProjectMismatch must be non-nil with non-empty message")
	}
	if errors.Is(errors.New(ErrDataDirProjectMismatch.Error()), ErrDataDirProjectMismatch) {
		t.Fatal("plain error with identical text must not match ErrDataDirProjectMismatch")
	}
	wrapped := fmt.Errorf("open desk: %w", ErrDataDirProjectMismatch)
	if !errors.Is(wrapped, ErrDataDirProjectMismatch) {
		t.Fatalf("wrapped error %v must match ErrDataDirProjectMismatch", wrapped)
	}

	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir, _ := initSentinelTestGitRepo(t)
	dataDir := filepath.Join(t.TempDir(), "desk")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	app := openSharedProjectApp(t, dataDir, repoDir, "main")

	if err := pgx.BeginFunc(t.Context(), app.db, func(tx pgx.Tx) error {
		return checkVersion(app, t.Context(), tx)
	}); err != nil {
		t.Fatalf("checkVersion matching project err = %v, want nil", err)
	}

	other := &App{project: app.project + "-other"}
	err := pgx.BeginFunc(t.Context(), app.db, func(tx pgx.Tx) error {
		return checkVersion(other, t.Context(), tx)
	})
	if !errors.Is(err, ErrDataDirProjectMismatch) {
		t.Fatalf("checkVersion mismatch err = %v, want ErrDataDirProjectMismatch", err)
	}
}

func TestErrBranchHeadsChanged(t *testing.T) {
	t.Parallel()

	if gitmerge.ErrBranchHeadsChanged == nil || gitmerge.ErrBranchHeadsChanged.Error() == "" {
		t.Fatal("ErrBranchHeadsChanged must be non-nil with non-empty message")
	}
	if errors.Is(errors.New(gitmerge.ErrBranchHeadsChanged.Error()), gitmerge.ErrBranchHeadsChanged) {
		t.Fatal("plain error with identical text must not match ErrBranchHeadsChanged")
	}

	repoDir, runGit := initSentinelTestGitRepo(t)
	runGit("switch", "-c", "feat/stale-tip")
	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "first commit on feature")
	staleTip := runGit("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "advance feature head")

	repo, err := gitcheck.Open(t.Context(), repoDir, "main")
	if err != nil {
		t.Fatalf("gitcheck.Open: %v", err)
	}

	// CheckCandidate must return ErrBranchHeadsChanged when branch head no longer matches tip.
	_, err = repo.CheckCandidate(t.Context(), "feat/stale-tip", staleTip, map[string]bool{staleTip: true}, true)
	if !errors.Is(err, gitmerge.ErrBranchHeadsChanged) {
		t.Fatalf("CheckCandidate err = %v, want ErrBranchHeadsChanged", err)
	}

	// EvaluateCandidate wraps CheckCandidate error via deskkit.BadRequest and preserves Unwrap.
	cand := deskmerge.Candidate{
		Action: "submit",
		Task:   "VRN-1412",
		Part:   "R2",
		Branch: "feat/stale-tip",
		SHA:    staleTip,
	}
	_, evalErr := deskmerge.EvaluateCandidate(t.Context(), cand, repo, []string{"a.txt"}, nil, true)
	if !errors.Is(evalErr, gitmerge.ErrBranchHeadsChanged) {
		t.Fatalf("EvaluateCandidate err = %v, want wrapped ErrBranchHeadsChanged", evalErr)
	}
	var appErr *deskkit.Error
	if !errors.As(evalErr, &appErr) {
		t.Fatalf("EvaluateCandidate err type = %T, want *deskkit.Error", evalErr)
	}
	if appErr.HTTPStatus() != http.StatusBadRequest {
		t.Fatalf("EvaluateCandidate HTTPStatus = %d, want %d", appErr.HTTPStatus(), http.StatusBadRequest)
	}
	wantMsg := "R2: " + gitmerge.ErrBranchHeadsChanged.Error()
	if evalErr.Error() != wantMsg {
		t.Fatalf("EvaluateCandidate err.Error() = %q, want %q", evalErr.Error(), wantMsg)
	}
	var humaErr huma.StatusError
	if mapped := deskkit.ToHumaError(evalErr); !errors.As(mapped, &humaErr) || humaErr.GetStatus() != http.StatusBadRequest {
		t.Fatalf("ToHumaError(evalErr) = %v, want HTTP 400", mapped)
	}
}
