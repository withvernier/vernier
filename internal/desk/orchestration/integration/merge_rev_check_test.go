package integration_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/gitcheck"
)

func TestMergeRejectsProofForOtherTreeOrSuite(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	oldTree := f.git("rev-parse", "HEAD^{tree}")
	plan := gitcheck.Integration{SHA: f.git("rev-parse", "HEAD")}
	plan.SyncHead = commitFileInWorktree(t, repo.Path, "new.txt", "sync\n", "sync")
	tree := f.git("rev-parse", "HEAD^{tree}")
	suite := merge.Suite{ID: "required", Commands: []string{"false"}}
	for _, proof := range []gitcheck.IntegrationProof{
		{Passed: true, Checks: suite.ID, Tree: oldTree},
		{Passed: true, Checks: "different", Tree: tree},
		{Passed: false, Checks: suite.ID, Tree: tree},
	} {
		got, err := suite.FastForwardProof(t.Context(), repo, plan, proof)
		var failure *merge.CheckError
		if got.Passed || !errors.As(err, &failure) || failure.Diagnostic.Code != l4CodeCheckFailed || failure.Diagnostic.TreeSHA != tree {
			t.Fatalf("proof %+v bypassed required check on sync tree %s: %+v, %v", proof, tree, got, err)
		}
	}
}

func waitForMarkerFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for marker %s", path)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func startPausedFastPathMerge(t *testing.T, f *mergeFixture, title, branch, file string) (string, string, func(), chan error) {
	t.Helper()
	repo := f.app.repos[f.app.project]
	baseMain := f.git("rev-parse", "main")
	_, sha, wtPath := f.acceptOnWorktree(t, title, branch, file, "package fp\n", baseMain)
	waitSetup, cancelSetup := context.WithTimeout(t.Context(), 10*time.Second)
	_ = f.app.mergeService().WaitMergePrewarmIdle(waitSetup)
	cancelSetup()

	marker := filepath.Join(t.TempDir(), "prepared")
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"touch '`+marker+`'"}`)
	f.read(t)
	mergeRev := f.Rev

	unlock, err := integration.LockRepoMerge(t.Context(), repo.Path)
	if err != nil {
		t.Fatal(err)
	}
	resCh := make(chan error, 1)
	go func() {
		_, _, mergeErr := f.app.mergeService().MergeReviewed(t.Context(), integration.MergeRequest{
			Rev:        mergeRev,
			Repo:       f.app.project,
			Source:     branch,
			Target:     "main",
			SHA:        sha,
			TargetHead: baseMain,
			Confirm:    true,
		})
		resCh <- mergeErr
	}()
	waitForMarkerFile(t, marker)
	return sha, wtPath, unlock, resCh
}

func TestMergeReviewedFastPathRechecksRefsPolicyAndRevDrift(t *testing.T) {
	t.Run("same rev unchanged refs succeeds via fast path", func(t *testing.T) {
		f := newMergeFixture(t)
		sha, _, unlock, resCh := startPausedFastPathMerge(t, f, "fast path ok", "feat/fp-ok", "fp_ok.go")
		unlock()
		if err := <-resCh; err != nil {
			t.Fatalf("fast-path MergeReviewed failed: %v", err)
		}
		if got := f.git("rev-parse", "main"); got != sha {
			t.Fatalf("main head = %s, want %s", got, sha)
		}
	})

	t.Run("same rev rejects changed source tip", func(t *testing.T) {
		f := newMergeFixture(t)
		baseMain := f.git("rev-parse", "main")
		_, wtPath, unlock, resCh := startPausedFastPathMerge(t, f, "fast path ref drift", "feat/fp-ref", "fp_ref.go")
		_ = commitFileInWorktree(t, wtPath, "extra.txt", "drift\n", "unreviewed drift")
		unlock()
		err := <-resCh
		if err == nil || !strings.Contains(err.Error(), "изменились") {
			t.Fatalf("expected ref-drift rejection, got %v", err)
		}
		if got := f.git("rev-parse", "main"); got != baseMain {
			t.Fatalf("main head changed on rejected merge: %s != %s", got, baseMain)
		}
	})

	t.Run("same rev rejects changed local check policy", func(t *testing.T) {
		f := newMergeFixture(t)
		baseMain := f.git("rev-parse", "main")
		_, _, unlock, resCh := startPausedFastPathMerge(t, f, "fast path policy drift", "feat/fp-pol", "fp_pol.go")
		t.Setenv("VRN_MERGE_CHECKS", `{"*":"true # changed"}`)
		unlock()
		err := <-resCh
		if !errors.Is(err, stale) {
			t.Fatalf("expected stale on changed check policy, got %v", err)
		}
		if got := f.git("rev-parse", "main"); got != baseMain {
			t.Fatalf("main head changed on policy drift: %s != %s", got, baseMain)
		}
	})

	t.Run("unrelated rev advance falls back to full revalidation and succeeds", func(t *testing.T) {
		f := newMergeFixture(t)
		repo := f.app.repos[f.app.project]
		sha, _, unlock, resCh := startPausedFastPathMerge(t, f, "fallback rev advance", "feat/fp-rev", "fp_rev.go")
		f.post(t, Command{Action: "create", Repo: repo.Key, Title: "unrelated rev bump"}, 200)
		unlock()
		if err := <-resCh; err != nil {
			t.Fatalf("fallback MergeReviewed after unrelated rev bump failed: %v", err)
		}
		if got := f.git("rev-parse", "main"); got != sha {
			t.Fatalf("main head = %s, want %s", got, sha)
		}
	})
}
