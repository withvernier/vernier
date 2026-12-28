package desk

import (
	"context"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/transaction"
	"vernier/internal/rag"
	"vernier/internal/research"
)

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
