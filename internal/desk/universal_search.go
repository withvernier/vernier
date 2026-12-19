package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
	"vernier/internal/security"
)

const (
	universalDefaultLimit = 20
	universalMaxLimit     = 50
	universalCodeTimeout  = 500 * time.Millisecond
)

func (a *App) searchUniversal(ctx context.Context, req UniversalSearchRequest) (UniversalSearchResponse, int) {
	raw := strings.TrimSpace(req.Query)
	limit := min(max(req.Limit, 0), universalMaxLimit)
	if limit == 0 {
		limit = universalDefaultLimit
	}
	if req.Scope == "code" && raw == "" {
		return a.searchCodeFiles(ctx, raw, limit, req.PreferredPaths)
	}
	if (req.Scope != "" && req.Scope != "code") || rag.ValidateQuery(raw) != nil {
		return UniversalSearchResponse{Status: rag.StatusBadQuery, Hits: []UniversalSearchHit{}}, http.StatusBadRequest
	}
	if hasSecret, _, err := security.HasSecrets(ctx, raw); err != nil || hasSecret {
		return UniversalSearchResponse{Status: rag.StatusBadQuery, Hits: []UniversalSearchHit{}}, http.StatusBadRequest
	}

	if req.Scope == "code" {
		return a.searchCodeFiles(ctx, raw, limit, nil)
	}

	search := knowledge.NewOperatorSearch(raw)
	a.collectUniversalDocsAndC4(ctx, search)
	a.collectUniversalDBEntities(ctx, search)
	a.collectUniversalCodeAndRAG(ctx, search)
	hits, total := search.Hits(ctx, limit, time.Now().UTC())
	status := rag.StatusOK
	if len(hits) == 0 {
		status = rag.StatusNoMatches
	}
	return UniversalSearchResponse{Query: raw, Status: status, Hits: hits, Total: total}, http.StatusOK
}

func (a *App) collectUniversalDocsAndC4(ctx context.Context, search *knowledge.OperatorSearch) {
	repo, ok := a.activeSearchRepo()
	if !ok {
		return
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil || sha == "" {
		return
	}
	repoDocs, err := repo.Documents(ctx, sha, knowledge.IsUniversalRepoDoc, "openspec/architecture.yaml", "openspec/specs", "openspec/changes", "docs", "README.md")
	if err != nil {
		repoDocs = map[string]string{}
	}
	scope := a.defaultFallbackScope()

	var hits []rag.Hit
	if a.db != nil {
		if res, _, hErr := a.searchHybridLocal(ctx, repo, scope, search.Query()); hErr == nil {
			hits = res.Hits
		}
	} else if idx, _, okIdx := a.localBM25Index(ctx, scope); okIdx {
		if res, bErr := rag.SearchBM25(idx, scope, rag.BackendLocalBM25, search.Query(), ""); bErr == nil {
			hits = res.Hits
		}
	}
	search.AddDocuments(repoDocs, scope, hits, a.db != nil)
}

func (a *App) collectUniversalDBEntities(ctx context.Context, search *knowledge.OperatorSearch) {
	if a.db == nil {
		return
	}
	var raw json.RawMessage
	if a.db.QueryRow(ctx, stateQuery).Scan(&raw) == nil {
		search.AddState(raw)
	}
	if rows, err := dbgen.New(a.db).ZoneListAll(ctx); err == nil {
		search.AddZones(rows)
	}
}

func (a *App) collectUniversalCodeAndRAG(ctx context.Context, search *knowledge.OperatorSearch) {
	codeCtx, cancel := context.WithTimeout(ctx, universalCodeTimeout)
	defer cancel()
	if a.db != nil {
		if rows, err := dbgen.New(a.db).RagSearchLexical(codeCtx, dbgen.RagSearchLexicalParams{Query: search.Query(), RowLimit: 24}); err == nil {
			search.AddRAG(rows)
		}
	}
	if repo, ok := a.activeSearchRepo(); ok {
		if sha, err := repo.Head(codeCtx, repo.Branch); err == nil && sha != "" {
			search.AddGitCode(codeCtx, repo.Path, sha, runReadOnlyGit)
		}
	}
}
