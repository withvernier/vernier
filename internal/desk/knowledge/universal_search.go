package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/rag"
	"vernier/internal/security"
)

// UniversalSearchRequest is the payload for POST /api/search/universal.
type UniversalSearchRequest struct {
	PreferredPaths []string `json:"preferred_paths,omitempty" maxItems:"16" doc:"Project-relative paths to validate and prioritize in empty code searches"`
	Query          string   `json:"query" required:"false" doc:"Free-text search query across the whole project"`
	Scope          string   `json:"scope,omitempty" doc:"Use code for file names and contents, or recently changed files when the query is empty"`
	Limit          int      `json:"limit,omitempty" doc:"Maximum number of unified results (default 20, max 50)"`
}

// UniversalSearchResponse is the typed envelope returned by POST /api/search/universal.
type UniversalSearchResponse struct {
	Query  string               `json:"query"`
	Status string               `json:"status"`
	Hits   []UniversalSearchHit `json:"hits"`
	Total  int                  `json:"total"`
}

// UniversalSearch combines the operator's authorized state with indexed documents and Git.
type UniversalSearch struct {
	*SearchService
	Queries   *dbgen.Queries
	ReadState func(context.Context) (json.RawMessage, error)
	RunGit    func(context.Context, string, ...string) (string, error)
}

const (
	universalDefaultLimit = 20
	universalMaxLimit     = 50
	universalCodeTimeout  = 500 * time.Millisecond
)

func (a *UniversalSearch) SearchUniversal(ctx context.Context, req UniversalSearchRequest) (UniversalSearchResponse, int) {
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

	search := NewOperatorSearch(raw)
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

func (a *UniversalSearch) collectUniversalDocsAndC4(ctx context.Context, search *OperatorSearch) {
	repo, ok := a.ActiveRepo()
	if !ok {
		return
	}
	sha, err := repo.Head(ctx, repo.Branch)
	if err != nil || sha == "" {
		return
	}
	repoDocs, err := repo.Documents(ctx, sha, IsUniversalRepoDoc, "openspec/architecture.yaml", "openspec/specs", "openspec/changes", "docs", "README.md")
	if err != nil {
		repoDocs = map[string]string{}
	}
	scope := a.FallbackScope()

	var hits []rag.Hit
	if a.Queries != nil {
		if res, _, hErr := a.SearchHybrid(ctx, repo, scope, search.Query()); hErr == nil {
			hits = res.Hits
		}
	} else if idx, _, okIdx := a.BM25Index(ctx, scope); okIdx {
		if res, bErr := rag.SearchBM25(idx, scope, rag.BackendLocalBM25, search.Query(), ""); bErr == nil {
			hits = res.Hits
		}
	}
	search.AddDocuments(repoDocs, scope, hits, a.Queries != nil)
}

func (a *UniversalSearch) collectUniversalDBEntities(ctx context.Context, search *OperatorSearch) {
	if a.Queries == nil {
		return
	}
	if raw, err := a.ReadState(ctx); err == nil {
		search.AddState(raw)
	}
	if rows, err := a.Queries.ZoneListAll(ctx); err == nil {
		search.AddZones(rows)
	}
}

func (a *UniversalSearch) collectUniversalCodeAndRAG(ctx context.Context, search *OperatorSearch) {
	codeCtx, cancel := context.WithTimeout(ctx, universalCodeTimeout)
	defer cancel()
	if a.Queries != nil {
		if rows, err := a.Queries.RagSearchLexical(codeCtx, dbgen.RagSearchLexicalParams{Query: search.Query(), RowLimit: 24}); err == nil {
			search.AddRAG(rows)
		}
	}
	if repo, ok := a.ActiveRepo(); ok {
		if sha, err := repo.Head(codeCtx, repo.Branch); err == nil && sha != "" {
			search.AddGitCode(codeCtx, repo.Path, sha, a.RunGit)
		}
	}
}
