package desk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/plugindesk"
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
		mux.HandleFunc("GET /api/rag/read", wrap(func(handler *knowledge.RAGHandler, w http.ResponseWriter, r *http.Request) {
			readRAGDocument(a, handler, w, r)
		}))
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
			preview := knowledge.GitPreview{Repo: searchFor(a).KnowledgeRepo, Project: a.project}
			preview.ServeHTTP(w, r)
		})
	})
}

// SetRAGEmbedder overrides the RAG dense embedder for this App instance.
func (a *App) SetRAGEmbedder(emb rag.Embedder) {
	a.retrieval.RAG(a.db).SetRAGEmbedder(emb)
}

func (a *App) SetRAGReranker(r rag.Reranker) { a.retrieval.RAG(a.db).SetRAGReranker(r) }

func currentPlugins(a *App) *plugindesk.Runtime {
	if a == nil {
		return nil
	}
	a.pluginsMu.Lock()
	defer a.pluginsMu.Unlock()
	return a.plugins
}

func ragHandler(a *App) *knowledge.RAGHandler {
	return &knowledge.RAGHandler{
		Service: a.retrieval.RAG(a.db),
		BinaryExtractor: func() rag.BinaryExtractor {
			return plugindesk.NewOfficeBinaryExtractor(func() *plugindesk.Runtime { return currentPlugins(a) }, rag.DefaultBinaryExtractor())
		},
	}
}

func readRAGDocument(a *App, handler *knowledge.RAGHandler, w http.ResponseWriter, r *http.Request) {
	scope := vernierURIContext(a)
	if scope.SelectedProjectID != "" && isVernierV3URI(r.URL.Query().Get("uri")) {
		sources, err := vernierURISources(a, r.Context())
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

func searchFor(a *App) *search.Service {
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

func researchProvider() (research.Provider, error) {
	return research.NewDefaultProvider()
}

func researchService(a *App) knowledge.ResearchService {
	if a == nil || a.db == nil {
		return knowledge.ResearchService{}
	}
	return knowledge.ResearchService{
		Queries: dbgen.New(a.db),
		Provider: func() (research.Provider, error) {
			return plugindesk.NewResearchPluginProvider(func() *plugindesk.Runtime { return currentPlugins(a) }, researchProvider), nil
		},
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
	zones := func() *knowledge.Zones { return searchFor(a).Zones() }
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
	return searchFor(a).Claims()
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

// Legacy requests retain the readers' historical response format and lookup rules.
func isVernierV3URI(raw string) bool {
	scheme, rest, ok := strings.Cut(strings.TrimSpace(raw), "://")
	authority, _, _ := strings.Cut(rest, "/")
	return ok && strings.EqualFold(scheme, "vernier") && !strings.EqualFold(authority, "resources")
}

func vernierURIContext(a *App) knowledge.VernierURIContext {
	ref := a.identity
	repo, ok := a.repos[a.project]
	if a.project == "" || !ok || ref.ProjectID == "" || ref.RepositoryID == "" {
		return knowledge.VernierURIContext{}
	}
	return knowledge.VernierURIContext{
		// Desk serves one persisted project per App. Use its stable ID for
		// self until Desk has an independent instance registry.
		InstanceID:           ref.ProjectID,
		SelectedProjectID:    ref.ProjectID,
		SelectedRepositoryID: ref.RepositoryID,
		Projects: []knowledge.VernierURIProject{{
			ID:                  ref.ProjectID,
			DefaultRepositoryID: ref.RepositoryID,
			Repositories: []knowledge.VernierURIRepository{{
				ID:         ref.RepositoryID,
				LegacyKeys: []string{repo.Key},
			}},
		}},
	}
}

func vernierURISources(a *App, ctx context.Context) ([]knowledge.VernierURISource, error) {
	// The App database is the active project's RAG store. Resolution only
	// needs the registered source keys.
	keys, err := dbgen.New(a.db).ListRagSourceKeys(ctx)
	if err != nil {
		return nil, err
	}
	sources := make([]knowledge.VernierURISource, 0, len(keys))
	for _, key := range keys {
		sources = append(sources, knowledge.VernierURISource{Slug: strings.ToLower(key), StorageKey: key})
	}
	return sources, nil
}

type pinnedBriefResponse struct {
	Briefs []knowledge.PinnedBrief `json:"briefs"`
}

// pinnedBriefUpdate describes an operator-authored replacement. The expected
// revision is required and zero creates the first revision of the slice.
type pinnedBriefUpdate struct {
	Scope            knowledge.SharedContextScope `json:"scope"`
	ExpectedRevision *int64                       `json:"expected_revision"`
	Body             string                       `json:"body"`
	Confidentiality  rag.Confidentiality          `json:"confidentiality,omitempty"`
}

type pinnedBriefReceipt struct {
	Scope    knowledge.SharedContextScope `json:"scope"`
	Revision int64                        `json:"revision"`
}

func registerSharedContextMux(mux *http.ServeMux, a *App) {
	mux.HandleFunc("GET /api/shared-context/brief", func(w http.ResponseWriter, r *http.Request) {
		getPinnedBrief(a, w, r)
	})
	mux.HandleFunc("PUT /api/shared-context/brief", func(w http.ResponseWriter, r *http.Request) {
		putPinnedBrief(a, w, r)
	})
}

func getPinnedBrief(a *App, w http.ResponseWriter, r *http.Request) {
	project, params, ok := pinnedBriefProject(a, w, r)
	if !ok {
		return
	}
	scope := knowledge.SharedContextGlobal
	if asserted, present := params["scope"]; present {
		if len(asserted) != 1 || !validPinnedBriefScope(knowledge.SharedContextScope(asserted[0])) {
			writeSecurityError(w, r, http.StatusBadRequest, "Invalid pinned brief scope.")
			return
		}
		scope = knowledge.SharedContextScope(asserted[0])
	}
	provider := knowledge.NewLocalPG17Provider(a.db)
	briefs, err := provider.RecallPinnedBriefSnapshot(r.Context(), knowledge.SharedContextQuery{
		ProjectID: project, Scope: scope,
	})
	if err != nil {
		writePinnedBriefError(w, r, err)
		return
	}
	if briefs == nil {
		briefs = []knowledge.PinnedBrief{}
	}
	deskkit.WriteJSON(w, http.StatusOK, pinnedBriefResponse{Briefs: briefs})
}

func putPinnedBrief(a *App, w http.ResponseWriter, r *http.Request) {
	project, _, ok := pinnedBriefProject(a, w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		writePinnedBriefError(w, r, knowledge.ErrSharedContextAccess)
		return
	}
	update, ok := decodePinnedBriefUpdate(w, r)
	if !ok {
		return
	}

	revision := *update.ExpectedRevision + 1
	// This endpoint is for direct operator authorship. Imported inputs,
	// provenance labels and actor identity cannot be asserted by the caller.
	provenance := rag.Provenance{
		TrustLevel: rag.TrustTrustedLocal, Origin: rag.OriginHumanDirect,
		Confidentiality: update.Confidentiality,
	}
	write := knowledge.SharedContextWrite{
		SessionProvenance: provenance,
		Brief: &knowledge.PinnedBrief{
			SharedContextRecord: knowledge.SharedContextRecord{
				ProjectID: project, Scope: update.Scope, Provenance: provenance,
				Anchor: knowledge.SharedContextAnchor{
					SourceURI:     "desk://" + url.PathEscape(project) + "/shared-context/brief/" + string(update.Scope),
					Revision:      strconv.FormatInt(revision, 10),
					ContentSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(update.Body))),
				},
			},
			Revision: revision, Body: update.Body,
		},
	}
	// Validate against the provider's content budget before mapping storage errors.
	if err := write.Validate(ctx); err != nil {
		if errors.Is(err, knowledge.ErrSharedContextAccess) || errors.Is(err, rag.ErrProvenanceDenied) {
			writePinnedBriefError(w, r, err)
		} else {
			writeSecurityError(w, r, http.StatusBadRequest, err.Error())
		}
		return
	}
	if err := knowledge.NewLocalPG17Provider(a.db).Retain(ctx, write); err != nil {
		writePinnedBriefError(w, r, err)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, pinnedBriefReceipt{Scope: update.Scope, Revision: revision})
}

func pinnedBriefProject(a *App, w http.ResponseWriter, r *http.Request) (string, url.Values, bool) {
	w.Header().Set("Cache-Control", "no-store")
	project := projectIDForIdentity(a)
	if a.db == nil || project == "" {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "Pinned brief storage is unavailable.")
		return "", nil, false
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Invalid query string.")
		return "", nil, false
	}
	if asserted, present := params["project_id"]; present && (len(asserted) != 1 || asserted[0] != project) {
		writeSecurityError(w, r, http.StatusForbidden, "Requested project does not match this Desk.")
		return "", nil, false
	}
	return project, params, true
}

func decodePinnedBriefUpdate(w http.ResponseWriter, r *http.Request) (pinnedBriefUpdate, bool) {
	var update pinnedBriefUpdate
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&update); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeSecurityError(w, r, http.StatusBadRequest, "Expected a single pinned brief update with scope, expected_revision, body and optional confidentiality.")
		return update, false
	}
	if !validPinnedBriefScope(update.Scope) || update.ExpectedRevision == nil ||
		*update.ExpectedRevision < 0 || *update.ExpectedRevision == math.MaxInt64 || strings.ContainsRune(update.Body, 0) {
		writeSecurityError(w, r, http.StatusBadRequest, "Invalid pinned brief scope, revision or body.")
		return update, false
	}
	if update.Confidentiality == "" {
		update.Confidentiality = rag.ConfidentialityPublic
	}
	return update, true
}

func validPinnedBriefScope(scope knowledge.SharedContextScope) bool {
	switch scope {
	case knowledge.SharedContextGlobal, knowledge.SharedContextPlan, knowledge.SharedContextWorker, knowledge.SharedContextChief:
		return true
	default:
		return false
	}
}

func writePinnedBriefError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, knowledge.ErrSharedContextAccess), errors.Is(err, rag.ErrProvenanceDenied):
		writeSecurityError(w, r, http.StatusForbidden, "Pinned brief access or provenance denied.")
	case errors.Is(err, knowledge.ErrPinnedBriefRevisionConflict):
		writeSecurityError(w, r, http.StatusConflict, "Pinned brief revision has changed.")
	case errors.Is(err, knowledge.ErrSharedContextStaleInput):
		writeSecurityError(w, r, http.StatusConflict, "Pinned brief source is stale.")
	default:
		writeSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
	}
}
