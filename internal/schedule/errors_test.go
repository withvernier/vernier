package schedule

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/errx"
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
			name:     "local_branch_commit_required",
			sentinel: ErrLocalBranchCommitRequired,
			wantKind: errx.KindPreconditionFailed,
			wantCode: "schedule.error.local_branch_commit_required",
			wantPub:  "требуется локальная ветка с коммитом",
		},
		{
			name:     "missing_repo_path",
			sentinel: ErrMissingRepoPath,
			wantKind: errx.KindNotFound,
			wantCode: "schedule.error.missing_repo_path",
			wantPub:  "не найден локальный путь репозитория",
		},
		{
			name:     "branches_changed",
			sentinel: ErrBranchesChanged,
			wantKind: errx.KindConflict,
			wantCode: "schedule.error.branches_changed",
			wantPub:  "ветки изменились во время проверки",
		},
	}

	cause := errors.New("git rev-parse failed")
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
			if errors.Is(errors.New(tc.sentinel.Error()), tc.sentinel) || errors.Is(errors.New(tc.wantPub), tc.sentinel) {
				t.Fatal("plain error must not match errx sentinel")
			}

			wrapped := errx.WrapSentinel(tc.sentinel, cause)
			if tc.sentinel.Cause != nil {
				t.Fatal("WrapSentinel must not mutate sentinel")
			}
			if !errors.Is(wrapped, tc.sentinel) || !errors.Is(wrapped, cause) {
				t.Fatalf("WrapSentinel must match both sentinel and cause: %v", wrapped)
			}
			chained := fmt.Errorf("schedule probe: %w", wrapped)
			if !errors.Is(chained, tc.sentinel) || errx.CodeOf(chained) != tc.wantCode {
				t.Fatalf("fmt.Errorf chain lost sentinel/code: %v", chained)
			}
			var xe *errx.Error
			if !errors.As(chained, &xe) || xe.Code != tc.wantCode {
				t.Fatalf("errors.As(*errx.Error) = %+v, want code %q", xe, tc.wantCode)
			}
		})
	}
}

func TestSentinelErrorsAreDistinct(t *testing.T) {
	t.Parallel()

	sentinels := []error{
		ErrLocalBranchCommitRequired,
		ErrMissingRepoPath,
		ErrBranchesChanged,
	}
	for i, err := range sentinels {
		if err == nil || err.Error() == "" {
			t.Fatalf("sentinel[%d] must be non-nil with non-empty message", i)
		}
		for j, other := range sentinels {
			if i != j && errors.Is(err, other) {
				t.Fatalf("sentinel %q must not match %q", err, other)
			}
		}
	}
}

func TestPendingProbeReturnsSentinelErrors(t *testing.T) {
	t.Parallel()

	t.Run("missing repo path", func(t *testing.T) {
		t.Parallel()
		g := &pendingGroup{accepted: map[string]bool{}}
		check := g.probe(t.Context(), Snapshot{}, Task{Number: 1, Repo: "repo", Branch: "main"}, nil)
		if _, err := check("deadbeef"); !errors.Is(err, ErrMissingRepoPath) {
			t.Fatalf("probe err = %v, want ErrMissingRepoPath", err)
		}
	})

	t.Run("missing local branch or head commit", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			branch string
			head   string
		}{
			{name: "empty branch", branch: "", head: "abc1234"},
			{name: "empty head", branch: "main", head: ""},
			{name: "both empty", branch: "", head: ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				g := &pendingGroup{accepted: map[string]bool{}}
				wc := func(context.Context, Snapshot, Task) (string, string, error) {
					return tc.branch, tc.head, nil
				}
				check := g.probe(t.Context(), Snapshot{}, Task{Number: 1, Repo: "repo", Branch: "main"}, wc)
				if _, err := check("deadbeef"); !errors.Is(err, ErrLocalBranchCommitRequired) {
					t.Fatalf("probe err = %v, want ErrLocalBranchCommitRequired", err)
				}
			})
		}
	})

	t.Run("branches changed during check", func(t *testing.T) {
		repo := initTestRepo(t)

		gitRun(t, repo, "checkout", "-b", "feat/review-change")
		if err := os.WriteFile(filepath.Join(repo, "keep.go"), []byte("package keep\n// pending\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, repo, "add", "keep.go")
		gitRun(t, repo, "commit", "-m", "pending review commit")
		reviewSHA := gitRun(t, repo, "rev-parse", "HEAD")

		gitRun(t, repo, "checkout", "main")
		snap := Snapshot{
			Rev:   1,
			Repos: map[string]Repo{"repo": {Path: repo, Branch: "main"}},
		}
		task := Task{Number: 2, Repo: "repo", Branch: "main"}
		g := &pendingGroup{accepted: map[string]bool{reviewSHA: false}}

		check := g.probe(t.Context(), snap, task, nil)

		// Advance target branch head after probe captured divergence.
		if err := os.WriteFile(filepath.Join(repo, "moved.go"), []byte("package moved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, repo, "add", "moved.go")
		gitRun(t, repo, "commit", "-m", "advance main during check")

		if _, err := check(reviewSHA); !errors.Is(err, ErrBranchesChanged) {
			t.Fatalf("probe err = %v, want ErrBranchesChanged", err)
		}
	})
}
