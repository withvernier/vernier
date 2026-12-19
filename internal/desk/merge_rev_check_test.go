package desk

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/gitcheck"
)

func TestMergeRejectsPolicyChangeWithoutDeskRevision(t *testing.T) {
	f := newMergeFixture(t)
	dir := isolateMergeHome(t)
	sha := f.accept(t, "policy changes during verification")
	base := f.git("rev-parse", "main")
	path := filepath.Join(dir, f.app.project+".json")
	// Replace the isolated policy as the original successful check finishes.
	const replacement = `{"*":"false"}`
	if err := os.WriteFile(path+".next", []byte(replacement), 0600); err != nil {
		t.Fatal(err)
	}
	policy := fmt.Sprintf(`{"*":"mv '%s.next' '%s'"}`, path, path)
	if err := os.WriteFile(path, []byte(policy), 0600); err != nil {
		t.Fatal(err)
	}
	input := mergeRequest{Rev: f.Rev, Repo: f.app.project, Source: "feat/one", Target: "main", SHA: sha, TargetHead: base, Confirm: true}
	_, _, err := f.app.mergeReviewed(t.Context(), input)
	if got, readErr := os.ReadFile(path); readErr != nil || string(got) != replacement {
		t.Fatalf("check did not update policy: %s (%v)", got, readErr)
	}
	if !errors.Is(err, stale) || f.git("rev-parse", "main") != base {
		t.Fatalf("expected stale proof and unchanged main, got %v", err)
	}
}

func TestMergeRejectsProofForOtherTreeOrSuite(t *testing.T) {
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	oldTree := f.git("rev-parse", "HEAD^{tree}")
	plan := gitcheck.Integration{SHA: f.git("rev-parse", "HEAD")}
	plan.SyncHead = commitFileInWorktree(t, repo.Path, "new.txt", "sync\n", "sync")
	tree := f.git("rev-parse", "HEAD^{tree}")
	suite := mergeSuite{id: "required", commands: []string{"false"}}
	for _, proof := range []gitcheck.IntegrationProof{
		{Passed: true, Checks: suite.id, Tree: oldTree},
		{Passed: true, Checks: "different", Tree: tree},
		{Passed: false, Checks: suite.id, Tree: tree},
	} {
		got, err := suite.fastForwardProof(t.Context(), repo, plan, proof)
		var failure *mergeCheckError
		if got.Passed || !errors.As(err, &failure) || failure.Diagnostic.Code != l4CodeCheckFailed || failure.Diagnostic.TreeSHA != tree {
			t.Fatalf("proof %+v bypassed required check on sync tree %s: %+v, %v", proof, tree, got, err)
		}
	}
}
