package merge

import (
	"testing"

	"vernier/internal/gitcheck"
)

func TestIntegrationProofCacheIsolation(t *testing.T) {
	repo := gitcheck.Repository{Key: "app", Path: t.TempDir(), Branch: "main"}
	key := integrationProofKey{repo: repo, tree: "tree", checks: "suite", policyCommit: "policy"}
	proof := gitcheck.IntegrationProof{Passed: true, Tree: key.tree, Checks: key.checks}
	storeIntegrationProof(key, proof)
	if got, ok := lookupIntegrationProof(key); !ok || got != proof {
		t.Fatalf("cached proof = %+v, found = %v", got, ok)
	}
	for _, change := range []func(*integrationProofKey){
		func(k *integrationProofKey) { k.repo.Path += "-other" },
		func(k *integrationProofKey) { k.repo.Branch = "other" },
		func(k *integrationProofKey) { k.tree = "other" },
		func(k *integrationProofKey) { k.checks = "other" },
		func(k *integrationProofKey) { k.policyCommit = "other" },
	} {
		other := key
		change(&other)
		if _, ok := lookupIntegrationProof(other); ok {
			t.Errorf("reused proof for changed key %+v", other)
		}
	}
}

func TestSuiteConfirmsOnlySuccessfulMatchingProof(t *testing.T) {
	suite := Suite{ID: "suite"}
	proof := gitcheck.IntegrationProof{Passed: true, Tree: "tree", Checks: suite.ID}
	if !suite.Confirms(proof, proof.Tree) {
		t.Fatal("matching proof was rejected")
	}
	if suite.Confirms(proof, "other") || (Suite{ID: "other"}).Confirms(proof, proof.Tree) {
		t.Fatal("accepted proof for another tree or suite")
	}
	proof.Passed = false
	if suite.Confirms(proof, proof.Tree) {
		t.Fatal("accepted failed proof")
	}
	proof.Passed = true
	proof.Tree = ""
	if suite.Confirms(proof, "") {
		t.Fatal("accepted empty tree")
	}
	proof.Tree, proof.Checks = "tree", ""
	if (Suite{}).Confirms(proof, proof.Tree) {
		t.Fatal("accepted empty suite")
	}
}
