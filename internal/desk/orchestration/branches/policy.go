package branches

import (
	"context"
	"strings"

	"vernier/internal/desk/project"
	"vernier/internal/desk/reviewpolicy"
)

func loadPolicyFromGitBranch(ctx context.Context, repoPath, branch string) (reviewpolicy.RiskPolicy, bool) {
	raw, err := project.ReadBranchFile(ctx, repoPath, branch, reviewpolicy.RepoPolicyRelPath)
	if err != nil {
		return reviewpolicy.RiskPolicy{}, false
	}
	policy, parseErr := reviewpolicy.ParsePolicyYAML(raw)
	if parseErr != nil {
		return reviewpolicy.FailClosedPolicy(parseErr), true
	}
	return policy, true
}

func (a *Service) LoadActivePolicy() reviewpolicy.RiskPolicy {
	if a == nil || a.Project == "" {
		return reviewpolicy.DefaultRiskPolicy()
	}
	repo, ok := a.ActiveRepo()
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return reviewpolicy.DefaultRiskPolicy()
	}
	if policy, found := loadPolicyFromGitBranch(context.Background(), repo.Path, repo.Branch); found {
		return policy
	}
	return reviewpolicy.LoadRepoPolicy(repo.Path)
}
