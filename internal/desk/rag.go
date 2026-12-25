package desk

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/transaction"
	"vernier/internal/rag"
	"vernier/internal/research"
)

func registerRetrievalFeatureRoutes(reg *RouteRegistry) {
	reg.MustRegisterMux("rag", func(mux *http.ServeMux, a *App) {
		wrap := func(fn func(*knowledge.RAGHandler, http.ResponseWriter, *http.Request)) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				if a == nil || a.db == nil {
					writeSecurityError(w, r, http.StatusServiceUnavailable, "База данных недоступна.")
					return
				}
				fn(ragHandler(a), w, r)
			}
		}
		mux.HandleFunc("GET /api/rag/sources", wrap((*knowledge.RAGHandler).ListSources))
		mux.HandleFunc("POST /api/rag/sources", wrap((*knowledge.RAGHandler).UpsertSource))
		mux.HandleFunc("DELETE /api/rag/sources/{key}", wrap((*knowledge.RAGHandler).DeleteSource))
		mux.HandleFunc("POST /api/rag/reindex", wrap((*knowledge.RAGHandler).Reindex))
		mux.HandleFunc("GET /api/rag/search", wrap((*knowledge.RAGHandler).Search))
		mux.HandleFunc("GET /api/rag/read", wrap(a.readRAGDocument))
		ingest := func(fn func(*knowledge.RAGIngestHandler, http.ResponseWriter, *http.Request)) http.HandlerFunc {
			return wrap(func(handler *knowledge.RAGHandler, w http.ResponseWriter, r *http.Request) {
				h := &knowledge.RAGIngestHandler{
					RAGHandler: handler, DataDir: a.authRoot, ActiveRepo: branchesFor(a).ActiveRepo,
				}
				fn(h, w, r)
			})
		}
		mux.HandleFunc("POST /api/rag/ingest/docs", ingest((*knowledge.RAGIngestHandler).IngestDocs))
		mux.HandleFunc("POST /api/rag/ingest/docs/{key}/sync", ingest((*knowledge.RAGIngestHandler).SyncDocs))
		mux.HandleFunc("POST /api/rag/sync/docs", ingest((*knowledge.RAGIngestHandler).SyncDocsBatch))
		mux.HandleFunc("POST /api/rag/ingest/packages", ingest((*knowledge.RAGIngestHandler).IngestPackages))
		mux.HandleFunc("POST /api/rag/ingest/folder", ingest((*knowledge.RAGIngestHandler).IngestFolder))
	})
	reg.MustRegisterMux("research", func(mux *http.ServeMux, a *App) {
		handler := search.Research{ResearchService: researchService(a)}.Handler()
		mux.HandleFunc("POST /api/agent/research/search", handler.Search)
		mux.HandleFunc("GET /api/agent/research/paper/{id...}", handler.FetchPaper)
	})
	reg.MustRegisterMux("git-file-preview", func(mux *http.ServeMux, a *App) {
		if knowledge.GitFilePreviewPath != "/api/git/file" {
			panic("unexpected GitFilePreviewPath: " + knowledge.GitFilePreviewPath)
		}
		mux.HandleFunc("GET /api/git/file", func(w http.ResponseWriter, r *http.Request) {
			preview := knowledge.GitPreview{Repo: a.search().KnowledgeRepo, Project: a.project}
			preview.ServeHTTP(w, r)
		})
	})
}

// SetRAGEmbedder overrides the RAG dense embedder for this App instance.
func (a *App) SetRAGEmbedder(emb rag.Embedder) {
	a.retrieval.RAG(a.db).SetRAGEmbedder(emb)
}

func (a *App) SetRAGReranker(r rag.Reranker) { a.retrieval.RAG(a.db).SetRAGReranker(r) }

func ragHandler(a *App) *knowledge.RAGHandler {
	return &knowledge.RAGHandler{Service: a.retrieval.RAG(a.db)}
}

func (a *App) readRAGDocument(handler *knowledge.RAGHandler, w http.ResponseWriter, r *http.Request) {
	scope := a.vernierURIContext()
	if scope.SelectedProjectID != "" && isVernierV3URI(r.URL.Query().Get("uri")) {
		sources, err := a.vernierURISources(r.Context())
		if err != nil {
			writeSecurityError(w, r, http.StatusInternalServerError, "Не удалось прочитать источники RAG.")
			return
		}
		scope.Projects[0].Sources = sources
		r = r.WithContext(knowledge.WithVernierURIContext(r.Context(), scope))
	}
	handler.Read(w, r)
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

func researchClient() (*research.Client, error) {
	return research.NewClient(research.Config{})
}

func researchService(a *App) knowledge.ResearchService {
	if a == nil || a.db == nil {
		return knowledge.ResearchService{}
	}
	return knowledge.ResearchService{
		Queries:       dbgen.New(a.db),
		Client:        researchClient,
		InternalError: internalAPIErrorMessage,
	}
}

const (
	ZoneConfirmed = knowledge.ZoneConfirmed
	ZonePrivate   = knowledge.ZonePrivate
	ZoneDerived   = knowledge.ZoneDerived
	maxBlobBytes  = knowledge.MaxBlobBytes
)

type syncSnapshotResponse = knowledge.SyncSnapshotResponse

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

func claimsFor(a *App) *knowledge.Claims {
	return a.search().Claims()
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
