package integrations

import (
	"testing"

	"vernier/internal/gitcheck"
)

func TestPRBranchesFollowActiveCheckout(t *testing.T) {
	active := "feature"
	s := PRService{ActiveBranch: func() string { return active }, BaseBranch: func() string { return "main" }}
	repo := gitcheck.Repository{Branch: "main"}
	for _, current := range []string{"feature", "other"} {
		active = current
		if source, target := s.resolvePRBranches(repo, "", ""); source != current || target != "main" {
			t.Fatalf("branches %q -> %q", source, target)
		}
	}
}
