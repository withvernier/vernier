package integration_test

import (
	"errors"
	"testing"

	"vernier/internal/desk/merge"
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
