package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/research"
)

func init() {
	registerResearchRoutes()
	opOnly, readRoles := []PrincipalRole{RoleOperator}, []PrincipalRole{RoleOperator, RoleAgent}
	routes := []struct {
		method, path string
		roles        []PrincipalRole
		fn           func(*knowledge.RAGHandler, http.ResponseWriter, *http.Request)
	}{
		{http.MethodGet, "/api/rag/sources", readRoles, (*knowledge.RAGHandler).ListSources},
		{http.MethodPost, "/api/rag/sources", opOnly, (*knowledge.RAGHandler).UpsertSource},
		{http.MethodDelete, "/api/rag/sources/{key}", opOnly, (*knowledge.RAGHandler).DeleteSource},
		{http.MethodPost, "/api/rag/reindex", opOnly, (*knowledge.RAGHandler).Reindex},
		{http.MethodGet, "/api/rag/search", readRoles, (*knowledge.RAGHandler).Search},
		{http.MethodGet, "/api/rag/read", readRoles, (*knowledge.RAGHandler).Read},
	}
	RegisterFeatureMux("rag", func(mux *http.ServeMux, a *App) {
		for _, rt := range routes {
			fn := rt.fn
			mux.HandleFunc(rt.method+" "+rt.path, func(w http.ResponseWriter, r *http.Request) {
				if a == nil || a.db == nil {
					writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
					return
				}
				fn(a.ragHandler(), w, r)
			})
		}
	})
	for _, rt := range routes {
		RegisterRouteACL(RouteACLRule{Method: rt.method, Path: rt.path, AllowedRoles: rt.roles})
	}
}

type ragReindexResponse = knowledge.RAGReindexResponse

func (a *App) ragState() *knowledge.RAGService {
	a.ragMu.Lock()
	defer a.ragMu.Unlock()
	if a.ragService == nil {
		a.ragService = knowledge.NewRAGService(a.db)
	}
	return a.ragService
}

// SetRAGEmbedder overrides the RAG dense embedder for this App instance.
func (a *App) SetRAGEmbedder(emb rag.Embedder) {
	a.ragState().SetRAGEmbedder(emb)
}

func (a *App) resolveRAGEmbedder() rag.Embedder { return a.ragState().Embedder() }

type ragRuntimeStatusDTO = knowledge.RuntimeStatus

func (a *App) SetRAGReranker(r rag.Reranker) { a.ragState().SetRAGReranker(r) }

func (a *App) setRAGModelPullFunc(fn knowledge.PullModelFunc) { a.ragState().SetModelPullFunc(fn) }

func (a *App) resolveRAGReranker() rag.Reranker { return a.ragState().Reranker() }

func (a *App) closeRAGRuntime() {
	if a == nil {
		return
	}
	a.ragMu.Lock()
	st := a.ragService
	a.ragService = nil
	a.ragMu.Unlock()
	if st != nil {
		st.Close()
	}
}

func (a *App) ragHandler() *knowledge.RAGHandler {
	return &knowledge.RAGHandler{Service: a.ragState(), WriteJSON: writeArtifactJSON}
}

func (a *App) handleRAGPullModel(w http.ResponseWriter, r *http.Request) {
	if a == nil {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "Сервер недоступен.")
		return
	}
	a.ragHandler().PullModel(w, r)
}

type SearchIssue = knowledge.SearchIssue
type SearchResponse = knowledge.SearchResponse
type searchQueryRequest = knowledge.SearchQueryRequest

const maxLocalSearchDocBytes = knowledge.MaxLocalSearchDocBytes

func (a *App) searchService() *knowledge.SearchService {
	service := &knowledge.SearchService{Repo: a.searchRepo, Active: a.activeRepo, BaseBranch: a.baseBranch, Cache: &a.knowledgeCache}
	if a.db != nil {
		service.Hybrid = a.hybridIndex()
	}
	return service
}

func (a *App) hybridIndex() *knowledge.HybridIndex {
	return &knowledge.HybridIndex{
		DB: a.db, IndexLock: &a.hybridMu, HasTrgm: a.hasTrgm,
		Embedder: a.embedder, EmbedBudget: a.hybridEmbedBudget,
		Warmup: a.triggerHybridWarmupForRepo,
	}
}

func (a *App) searchHybridLocal(ctx context.Context, repo gitcheck.Repository, scope, query string) (rag.SearchResult, []SearchIssue, error) {
	return a.searchService().SearchHybrid(ctx, repo, scope, query)
}

func (a *App) syncHybridIndex(ctx context.Context, repo gitcheck.Repository, sha, scope string) (bool, []SearchIssue, error) {
	return a.hybridIndex().Sync(ctx, repo, sha, scope)
}

func (a *App) triggerHybridWarmup() {
	if a.db == nil || a.embedder == nil || a.warmupCtx == nil {
		return
	}
	repo, ok := a.activeSearchRepo()
	if !ok {
		return
	}
	a.triggerHybridWarmupForRepo(repo, a.defaultFallbackScope())
}

func (a *App) triggerHybridWarmupForRepo(repo gitcheck.Repository, scope string) {
	if a.db == nil || a.embedder == nil || a.warmupCtx == nil || a.warmupCtx.Err() != nil {
		return
	}
	key, warm := a.hybridIndex().PrepareWarmup(a.warmupCtx, repo, scope)
	if warm == nil {
		return
	}
	a.warmupMu.Lock()
	if a.warmupInFlight == nil {
		a.warmupInFlight = map[string]struct{}{}
	}
	if _, busy := a.warmupInFlight[key]; busy {
		a.warmupMu.Unlock()
		return
	}
	a.warmupInFlight[key] = struct{}{}
	a.warmupWG.Add(1)
	a.warmupMu.Unlock()

	go func() {
		defer a.warmupWG.Done()
		defer func() {
			a.warmupMu.Lock()
			delete(a.warmupInFlight, key)
			a.warmupMu.Unlock()
		}()
		warm()
	}()
}

func (a *App) stopHybridWarmup() {
	if a.warmupCancel != nil {
		a.warmupCancel()
	}
	a.warmupWG.Wait()
}

// WaitHybridWarmup waits for any active background embedding warmup to finish.
func (a *App) WaitHybridWarmup() {
	a.warmupWG.Wait()
}

func (a *App) findContext(ctx context.Context, query string) ([]rag.Hit, error) {
	return a.searchService().Find(ctx, query)
}

func (a *App) searchContext(ctx context.Context, query string) (SearchResponse, int) {
	return a.searchService().Search(ctx, query)
}

func (a *App) searchRaw(ctx context.Context, raw []byte) (SearchResponse, int) {
	return a.searchService().SearchRaw(ctx, raw)
}

func (a *App) defaultFallbackScope() string { return a.searchService().FallbackScope() }

func (a *App) activeSearchRepo() (gitcheck.Repository, bool) { return a.searchService().ActiveRepo() }

func (a *App) searchRepo() (gitcheck.Repository, bool) {
	if a.project != "" {
		repo, ok := a.repos[a.project]
		return repo, ok
	}
	if len(a.repos) == 1 {
		for _, repo := range a.repos {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

func (a *App) searchUniversal(ctx context.Context, req UniversalSearchRequest) (UniversalSearchResponse, int) {
	service := knowledge.UniversalSearch{SearchService: a.searchService(), RunGit: runReadOnlyGit}
	if a.db != nil {
		service.Queries = dbgen.New(a.db)
		service.ReadState = func(ctx context.Context) (json.RawMessage, error) {
			var raw json.RawMessage
			err := a.db.QueryRow(ctx, stateQuery).Scan(&raw)
			return raw, err
		}
	}
	return service.SearchUniversal(ctx, req)
}

func registerResearchRoutes() {
	agentRoles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterFeatureMux("research", func(mux *http.ServeMux, a *App) {
		handler := knowledge.ResearchHandler{Service: a.researchService(), RecordTaint: a.maybeRecordResearchTaint}
		mux.HandleFunc("POST /api/agent/research/search", handler.Search)
		mux.HandleFunc("GET /api/agent/research/paper/{id...}", handler.FetchPaper)
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/agent/research/search", AllowedRoles: agentRoles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, PathPrefix: "/api/agent/research/paper/", AllowedRoles: agentRoles})
}

// SetResearchClient overrides the scientific research HTTP client for an App instance (used in offline tests).
func (a *App) SetResearchClient(c *research.Client) {
	a.researchOverride.Store(c)
}

func (a *App) researchClient() (*research.Client, error) {
	if cli := a.researchOverride.Load(); cli != nil {
		return cli, nil
	}
	return research.NewClient(research.Config{})
}

func (a *App) researchService() knowledge.ResearchService {
	if a == nil || a.db == nil {
		return knowledge.ResearchService{}
	}
	return knowledge.ResearchService{Queries: dbgen.New(a.db), Client: a.researchClient, Log: logNonFatalErr, InternalError: internalAPIErrorMessage}
}

func (a *App) maybeRecordResearchTaint(ctx context.Context, runID int64, taskID, source string) {
	if a == nil || a.db == nil || runID <= 0 || !deskkit.IsUUID(strings.TrimSpace(taskID)) {
		return
	}
	q := dbgen.New(a.db)
	marked, err := q.TaintMarkRun(ctx, dbgen.TaintMarkRunParams{
		ID:          runID,
		TaskID:      strings.TrimSpace(taskID),
		TaintSource: source,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logNonFatalErr("research.taint_mark_run", err)
		}
		return
	}
	if marked.ParentRunID != nil && *marked.ParentRunID > 0 {
		logNonFatalErr("research.taint_propagate_ancestors", q.TaintPropagateToAncestors(ctx, dbgen.TaintPropagateToAncestorsParams{
			TaintSource: fmt.Sprintf("child_run:%d:%s", marked.ID, source),
			ParentRunID: *marked.ParentRunID,
		}))
	}
}

// verifyActionCardCitations enforces the Citation Grounding Gate for Chief Coordinator Action Cards:
// every scientific citation (arxiv:ID, doi:DOI, openalex:W..., paper:ID) must exist in PG17 research_paper_cache.
func (e *deskChiefEngine) verifyActionCardCitations(ctx context.Context, q *dbgen.Queries, card coordinator.ActionCardDraft) error {
	texts := make([]string, 0, 3+len(card.Rationale))
	texts = append(texts, card.Title, card.Summary, card.Foil)
	texts = append(texts, card.Rationale...)
	return research.CheckCitations(ctx, texts, func(c context.Context, ref research.CitationRef) (bool, error) {
		return q.ResearchPaperExistsForCitation(c, dbgen.ResearchPaperExistsForCitationParams{
			PaperID: ref.CanonicalID,
			Doi:     ref.DOI,
		})
	})
}
