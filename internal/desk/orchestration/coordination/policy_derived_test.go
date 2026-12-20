package coordination_test

import (
	"path/filepath"
	"testing"

	"vernier/internal/desk/reviewpolicy"
)

func TestPolicyRepoDerivedPathsLoaded(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	pol := reviewpolicy.LoadRepoPolicy(repoRoot)
	if pol.Invalid {
		t.Fatalf("LoadRepoPolicy failed: %s", pol.ParseError)
	}
	if err := pol.ValidateDerivedPaths(); err != nil {
		t.Fatalf("ValidateDerivedPaths: %v", err)
	}
	if !pol.IsDerivedPath("internal/desk/dbgen/queries.sql.go") {
		t.Fatal("expected internal/desk/dbgen/queries.sql.go to be derived in repo policy")
	}
	if !pol.IsDerivedPath("web/openapi.json") {
		t.Fatal("expected web/openapi.json to be derived in repo policy")
	}
	if !pol.IsDerivedPath("web/src/api/generated/sdk.gen.ts") {
		t.Fatal("expected web/src/api/generated/sdk.gen.ts to be derived in repo policy")
	}
	if pol.IsDerivedPath("internal/desk/policy.go") {
		t.Fatal("expected internal/desk/policy.go not to be derived")
	}
}
