package knowledge

import (
	"context"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
)

func (a *SearchService) ActiveRepo() (gitcheck.Repository, bool) {
	repo, ok := a.Repo()
	if !ok {
		return gitcheck.Repository{}, false
	}
	return a.resolveHybridSearchRepo(repo), true
}

func (a *SearchService) resolveHybridSearchRepo(repo gitcheck.Repository) gitcheck.Repository {
	return selectSearchRepo(repo, a.Active, a.BaseBranch)
}

func selectSearchRepo(repo gitcheck.Repository, active deskkit.RepoProvider[gitcheck.Repository], base func() string) gitcheck.Repository {
	if activeRepo, ok := active(); ok && activeRepo.Key == repo.Key && activeRepo.Branch != "" {
		curBranch := NormalizeSearchBranch(repo.Branch)
		baseBranch := NormalizeSearchBranch(base())
		activeBranch := NormalizeSearchBranch(activeRepo.Branch)
		if activeBranch != baseBranch || curBranch == "" || curBranch == baseBranch {
			return activeRepo
		}
	}
	return repo
}

func (a *SearchService) SearchHybrid(ctx context.Context, repo gitcheck.Repository, scope, query string) (rag.SearchResult, []SearchIssue, error) {
	return a.Hybrid.Search(ctx, a.resolveHybridSearchRepo(repo), scope, query)
}
