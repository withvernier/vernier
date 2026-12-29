package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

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
