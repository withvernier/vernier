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
	"vernier/internal/errx"
	"vernier/internal/gitcheck"
	gitmerge "vernier/internal/gitcheck/merge"
)

func TestI18nSentinelErrxContract(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		sentinel *errx.Error
		wantKind errx.Kind
		wantCode string
		wantPub  string
	}{
		{
			name:     "desk_data_dir_project_mismatch",
			sentinel: ErrDataDirProjectMismatch,
			wantKind: errx.KindConflict,
			wantCode: "desk.error.data_dir_project_mismatch",
			wantPub:  "каталог привязан к другому проекту или режиму. Проверьте -data, -project, -repo и -branch",
		},
		{
			name:     "gitmerge_branch_heads_changed",
			sentinel: gitmerge.ErrBranchHeadsChanged,
			wantKind: errx.KindConflict,
			wantCode: "merge.error.branch_heads_changed",
			wantPub:  "вершины веток изменились. Повторите проверку",
		},
	}

	cause := errors.New("underlying state mismatch")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.sentinel == nil {
				t.Fatal("sentinel must be non-nil")
			}
			if tc.sentinel.Kind != tc.wantKind {
				t.Fatalf("Kind = %v, want %v", tc.sentinel.Kind, tc.wantKind)
			}
			if got := errx.CodeOf(tc.sentinel); got != tc.wantCode {
				t.Fatalf("CodeOf = %q, want %q", got, tc.wantCode)
			}
			if pub, ok := errx.PublicMessage(tc.sentinel); !ok || pub != tc.wantPub {
				t.Fatalf("PublicMessage = (%q, %v), want (%q, true)", pub, ok, tc.wantPub)
			}

			wrapped := errx.WrapSentinel(tc.sentinel, cause)
			if tc.sentinel.Cause != nil {
				t.Fatal("WrapSentinel must not mutate sentinel")
			}
			if !errors.Is(wrapped, tc.sentinel) || !errors.Is(wrapped, cause) {
				t.Fatalf("WrapSentinel must preserve sentinel and cause: %v", wrapped)
			}

			dkErr := deskkit.FromErrx(fmt.Errorf("desk boundary: %w", wrapped))
			if dkErr == nil || dkErr.HTTPStatus() != http.StatusConflict || dkErr.Code != tc.wantCode || dkErr.Detail != tc.wantPub {
				t.Fatalf("deskkit.FromErrx = %+v, want 409/code=%q/detail=%q", dkErr, tc.wantCode, tc.wantPub)
			}
			if !errors.Is(dkErr, tc.sentinel) {
				t.Fatal("deskkit.Error converted from errx must still match sentinel via errors.Is")
			}
			if pub, ok := deskkit.PublicMessage(wrapped); !ok || pub != tc.wantPub {
				t.Fatalf("deskkit.PublicMessage = (%q, %v), want (%q, true)", pub, ok, tc.wantPub)
			}
		})
	}
}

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
