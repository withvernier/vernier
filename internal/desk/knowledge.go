package desk

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
)

func (a *App) knowledgeRepo() (gitcheck.Repository, bool) {
	if a == nil || a.project == "" {
		return gitcheck.Repository{}, false
	}
	repo, ok := a.repos[a.project]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if active := a.activeBranch(); active != "" && (active != a.baseBranch() || repo.Branch == "" || repo.Branch == a.baseBranch()) {
		repo.Branch = active
	}
	return repo, true
}

func (a *App) readKnowledge(ctx context.Context) (knowledge.KnowledgeResponse, error) {
	repo, ok := a.knowledgeRepo()
	if !ok || a.project == "" {
		return knowledge.KnowledgeResponse{}, huma.Error404NotFound("Откройте Почту рабочего проекта.")
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return knowledge.KnowledgeResponse{}, huma.Error503ServiceUnavailable("Целевая ветка Git недоступна.")
	}
	return a.knowledgeCache.GetOrLoad(ctx, repo, sha, func(loadCtx context.Context) (knowledge.KnowledgeResponse, error) {
		return knowledge.BuildSnapshot(loadCtx, repo, sha, checkNoSecrets)
	})
}

func (a *App) readKnowledgeDoc(ctx context.Context, rawPath, rawURI string) (knowledge.KnowledgeDocResponse, error) {
	repo, ok := a.knowledgeRepo()
	if !ok || a.project == "" {
		return knowledge.KnowledgeDocResponse{}, huma.Error404NotFound("Откройте Почту рабочего проекта.")
	}
	return knowledge.ReadDocument(ctx, repo, rawPath, rawURI, checkNoSecrets)
}
