package search

import (
	"context"
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/observability"
	"vernier/internal/gitcheck"
)

type Service struct {
	*knowledge.SearchService
	DB           *pgxpool.Pool
	Project      string
	Repos        map[string]gitcheck.Repository
	ActiveBranch func() string
	CheckSecrets knowledge.SecretCheck
}

func (s *Service) StartWarmup() {
	if s.Hybrid == nil || s.Hybrid.Embedder == nil {
		return
	}
	if repo, ok := s.ActiveRepo(); ok {
		s.Hybrid.Warmup(repo, s.FallbackScope())
	}
}

func (s *Service) Universal(readState func(context.Context) (json.RawMessage, error), runGit func(context.Context, string, ...string) (string, error)) *knowledge.UniversalSearch {
	service := &knowledge.UniversalSearch{SearchService: s.SearchService, RunGit: runGit}
	if s.DB != nil {
		service.Queries = dbgen.New(s.DB)
		service.ReadState = readState
	}
	return service
}

func (s *Service) Zones() *knowledge.Zones {
	return &knowledge.Zones{Queries: dbgen.New(s.DB), Project: s.Project, CheckSecrets: s.CheckSecrets, RoundUSD: observability.RoundUSD}
}

func (s *Service) Claims(validID func(string) bool) *knowledge.Claims {
	claims := &knowledge.Claims{Queries: dbgen.New(s.DB), CheckSecrets: s.CheckSecrets, ValidID: validID}
	if repo, ok := s.Repos[s.Project]; s.Project != "" && ok {
		claims.Repo = &repo
	}
	return claims
}

func (a *Service) KnowledgeRepo() (gitcheck.Repository, bool) {
	if a == nil || a.Project == "" {
		return gitcheck.Repository{}, false
	}
	repo, ok := a.Repos[a.Project]
	if !ok {
		return gitcheck.Repository{}, false
	}
	if active := a.ActiveBranch(); active != "" && (active != a.BaseBranch() || repo.Branch == "" || repo.Branch == a.BaseBranch()) {
		repo.Branch = active
	}
	return repo, true
}

func (a *Service) ReadKnowledge(ctx context.Context) (knowledge.KnowledgeResponse, error) {
	repo, ok := a.KnowledgeRepo()
	if !ok || a.Project == "" {
		return knowledge.KnowledgeResponse{}, huma.Error404NotFound("Откройте Почту рабочего проекта.")
	}
	return a.Cache.Read(ctx, repo, a.CheckSecrets)
}

func (a *Service) ReadKnowledgeDoc(ctx context.Context, rawPath, rawURI string) (knowledge.KnowledgeDocResponse, error) {
	repo, ok := a.KnowledgeRepo()
	if !ok || a.Project == "" {
		return knowledge.KnowledgeDocResponse{}, huma.Error404NotFound("Откройте Почту рабочего проекта.")
	}
	return knowledge.ReadDocument(ctx, repo, rawPath, rawURI, a.CheckSecrets)
}

func (a *Service) SearchRepo() (gitcheck.Repository, bool) {
	if a.Project != "" {
		repo, ok := a.Repos[a.Project]
		return repo, ok
	}
	if len(a.Repos) == 1 {
		for _, repo := range a.Repos {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}
