package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/transaction"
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
				fn(ragHandler(a), w, r)
			})
		}
	})
	for _, rt := range routes {
		RegisterRouteACL(RouteACLRule{Method: rt.method, Path: rt.path, AllowedRoles: rt.roles})
	}
}

// SetRAGEmbedder overrides the RAG dense embedder for this App instance.
func (a *App) SetRAGEmbedder(emb rag.Embedder) {
	a.retrieval.RAG(a.db).SetRAGEmbedder(emb)
}

func (a *App) SetRAGReranker(r rag.Reranker) { a.retrieval.RAG(a.db).SetRAGReranker(r) }

func ragHandler(a *App) *knowledge.RAGHandler {
	return &knowledge.RAGHandler{Service: a.retrieval.RAG(a.db), WriteJSON: writeArtifactJSON}
}

func handleRAGPullModel(a *App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a == nil {
			writeSecurityError(w, r, http.StatusServiceUnavailable, "Сервер недоступен.")
			return
		}
		ragHandler(a).PullModel(w, r)
	}
}

type SearchIssue = knowledge.SearchIssue
type SearchResponse = knowledge.SearchResponse

const maxLocalSearchDocBytes = knowledge.MaxLocalSearchDocBytes

// SetEmbedder configures future searches. Active jobs keep their own configuration.
func (a *App) SetEmbedder(e *rag.HTTPEmbedder) {
	a.warmupMu.Lock()
	defer a.warmupMu.Unlock()
	a.embedder = e
}

// SetHybridEmbedBudget overrides the inline wait for missing chunk embeddings.
func (a *App) SetHybridEmbedBudget(d time.Duration) {
	a.warmupMu.Lock()
	defer a.warmupMu.Unlock()
	a.retrieval.EmbedBudget = d
}

func (a *App) search() *search.Service {
	branches := branchesFor(a)
	ss := &knowledge.SearchService{
		Active: branches.ActiveRepo, BaseBranch: branches.BaseBranch, Cache: &a.retrieval.Cache,
	}
	if a.db != nil {
		a.warmupMu.Lock()
		ss.Hybrid = a.retrieval.Hybrid(a.db, a.embedder, a.hasTrgm, search.Warmup{
			Context: a.warmupCtx, Mu: &a.warmupMu, Workers: &a.warmupWG, InFlight: &a.warmupInFlight,
		})
		a.warmupMu.Unlock()
	}
	service := &search.Service{
		SearchService: ss, DB: a.db, Project: a.project, Repos: a.repos,
		ActiveBranch: branches.ActiveBranch, CheckSecrets: transaction.CheckNoSecrets,
	}
	ss.Repo = service.SearchRepo
	return service
}

func stopHybridWarmup(a *App) {
	a.warmupMu.Lock()
	if a.warmupCancel != nil {
		a.warmupCancel()
	}
	a.warmupMu.Unlock()
	a.warmupWG.Wait()
}

// WaitHybridWarmup waits for any active background embedding warmup to finish.
func (a *App) WaitHybridWarmup() {
	a.warmupWG.Wait()
}

func registerResearchRoutes() {
	agentRoles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterFeatureMux("research", func(mux *http.ServeMux, a *App) {
		handler := search.Research{ResearchService: researchService(a)}.Handler()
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

func researchClient(a *App) (*research.Client, error) {
	if cli := a.researchOverride.Load(); cli != nil {
		return cli, nil
	}
	return research.NewClient(research.Config{})
}

func researchService(a *App) knowledge.ResearchService {
	if a == nil || a.db == nil {
		return knowledge.ResearchService{}
	}
	return knowledge.ResearchService{
		Queries: dbgen.New(a.db),
		Client:  func() (*research.Client, error) { return researchClient(a) },
		Log:     pgops.LogNonFatalErr, InternalError: internalAPIErrorMessage,
	}
}

const maxGitFilePreviewBytes = knowledge.MaxGitFilePreviewBytes

func init() {
	RegisterFeatureMux("git-file-preview", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+knowledge.GitFilePreviewPath, func(w http.ResponseWriter, r *http.Request) {
			preview := knowledge.GitPreview{Repo: a.search().KnowledgeRepo, Project: a.project, ValidSHA: transaction.GitSHAPattern.MatchString}
			preview.ServeHTTP(w, r)
		})
	})
	// Override the general agent GET allowlist for /api/git/.
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: knowledge.GitFilePreviewPath, AllowedRoles: []PrincipalRole{RoleOperator}})
}

const (
	ZoneConfirmed = knowledge.ZoneConfirmed
	ZonePrivate   = knowledge.ZonePrivate
	ZoneDerived   = knowledge.ZoneDerived
	maxBlobBytes  = knowledge.MaxBlobBytes
)

type (
	telemetryListResponse = knowledge.TelemetryListResponse
	syncSnapshotResponse  = knowledge.SyncSnapshotResponse
)

func registerZonesAPI(a *App, api huma.API) {
	zones := func() *knowledge.Zones { return a.search().Zones() }
	knowledge.RegisterZonesAPI(api, zones, a.transactions().CheckAnyActiveRunTaint)
	knowledge.RegisterTelemetryAPI(api, zones)
	reportsFor(a).RegisterDaySummary(api)
	knowledge.RegisterSyncAPI(api, func(ctx context.Context) (syncSnapshotResponse, error) { return zones().BuildSyncSnapshot(ctx) })
}

const (
	ClaimStateUnverified   = knowledge.ClaimStateUnverified
	ClaimStateVerified     = knowledge.ClaimStateVerified
	ClaimStateStaleInput   = knowledge.ClaimStateStaleInput
	ClaimStateContradicted = knowledge.ClaimStateContradicted
)

type (
	ClaimSourceInput = knowledge.ClaimSourceInput
)

func CanonicalSourceInputsDigest(inputs []ClaimSourceInput) string {
	return knowledge.CanonicalSourceInputsDigest(inputs)
}

func extractInputsFromSourceRef(raw json.RawMessage) []ClaimSourceInput {
	return knowledge.ExtractInputsFromSourceRef(raw)
}

func claimsFor(a *App) *knowledge.Claims {
	return a.search().Claims(transaction.SyncUUIDPattern.MatchString)
}

// Claim writes share Desk's command reservation and replay semantics.
func claimCommand[T any](a *App) knowledge.ClaimCommand[T] {
	return func(ctx context.Context, operation, id string, payload any, apply func() (T, bool, error)) (T, error) {
		return commands.ExecuteIdempotent(ctx, commandsFor(a), "developer", operation, id, payload, apply)
	}
}

func registerClaimsAPI(a *App, api huma.API) {
	handlers := knowledge.ClaimHandlers{
		Claims:   func() *knowledge.Claims { return claimsFor(a) },
		Create:   claimCommand[knowledge.ClaimView](a),
		Evidence: claimCommand[knowledge.ClaimEvidenceRecord](a),
	}
	handlers.Register(api)
}

// UniversalSearchRequest is the payload for POST /api/search/universal.
type UniversalSearchRequest = knowledge.UniversalSearchRequest

type UniversalSearchHit = knowledge.UniversalSearchHit

// UniversalSearchResponse is the typed envelope returned by POST /api/search/universal.
type UniversalSearchResponse = knowledge.UniversalSearchResponse
