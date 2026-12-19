package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/observability"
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
	return a.knowledgeCache.Read(ctx, repo, checkNoSecrets)
}

func (a *App) readKnowledgeDoc(ctx context.Context, rawPath, rawURI string) (knowledge.KnowledgeDocResponse, error) {
	repo, ok := a.knowledgeRepo()
	if !ok || a.project == "" {
		return knowledge.KnowledgeDocResponse{}, huma.Error404NotFound("Откройте Почту рабочего проекта.")
	}
	return knowledge.ReadDocument(ctx, repo, rawPath, rawURI, checkNoSecrets)
}

type gitFilePreview = knowledge.GitFilePreview

const maxGitFilePreviewBytes = knowledge.MaxGitFilePreviewBytes

func init() {
	RegisterFeatureMux("git-file-preview", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+knowledge.GitFilePreviewPath, func(w http.ResponseWriter, r *http.Request) {
			preview := knowledge.GitPreview{Repo: a.knowledgeRepo, Project: a.project, ValidSHA: gitSHAPattern.MatchString}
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
	blobCreateResponse       = knowledge.BlobCreateResponse
	blobGetResponse          = knowledge.BlobGetResponse
	contextZoneUpsertRequest = knowledge.ContextZoneUpsertRequest
	contextZoneRecord        = knowledge.ContextZoneRecord
	contextZonesListResponse = knowledge.ContextZonesListResponse

	telemetryListResponse = knowledge.TelemetryListResponse
	syncSnapshotResponse  = knowledge.SyncSnapshotResponse
)

func (a *App) zones() *knowledge.Zones {
	return &knowledge.Zones{Queries: dbgen.New(a.db), Project: a.project, CheckSecrets: checkNoSecrets, RoundUSD: observability.RoundUSD}
}

func (a *App) buildSyncSnapshot(ctx context.Context) (syncSnapshotResponse, error) {
	return a.zones().BuildSyncSnapshot(ctx)
}

func (a *App) upsertContextZone(ctx context.Context, req contextZoneUpsertRequest) (contextZoneRecord, error) {
	return a.zones().UpsertContextZoneForPrincipal(ctx, req, deskkit.Principal{Role: RoleOperator, ID: "operator:internal"})
}

type daySummaryResponse = observability.DaySummaryResponse

type daySummaryOutput struct {
	Body daySummaryResponse
}

func (a *App) registerZonesAPI(api huma.API) {
	knowledge.RegisterZonesAPI(api, a.zones, a.checkAnyActiveRunTaint)
	knowledge.RegisterTelemetryAPI(api, a.zones)
	huma.Register(api, huma.Operation{
		OperationID: "get-day-summary",
		Method:      http.MethodGet,
		Path:        "/api/day",
		Summary:     "Read Day Mode summary (A1-A3 priorities, active runs with telemetry, merges, zones)",
		Errors: []int{
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, _ *struct{}) (*daySummaryOutput, error) {
		resp, err := a.metrics().DaySummary(ctx)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &daySummaryOutput{Body: resp}, nil
	})
}

const (
	ClaimStateUnverified   = knowledge.ClaimStateUnverified
	ClaimStateVerified     = knowledge.ClaimStateVerified
	ClaimStateStaleInput   = knowledge.ClaimStateStaleInput
	ClaimStateContradicted = knowledge.ClaimStateContradicted
)

type (
	claimEvidenceCreateRequest = knowledge.ClaimEvidenceCreateRequest
	claimEvidenceRecord        = knowledge.ClaimEvidenceRecord
	claimView                  = knowledge.ClaimView
	claimsListResponse         = knowledge.ClaimsListResponse
	ClaimSourceInput           = knowledge.ClaimSourceInput
)

func CanonicalSourceInputsDigest(inputs []ClaimSourceInput) string {
	return knowledge.CanonicalSourceInputsDigest(inputs)
}
func extractInputsFromSourceRef(raw json.RawMessage) []ClaimSourceInput {
	return knowledge.ExtractInputsFromSourceRef(raw)
}

func (a *App) claims() *knowledge.Claims {
	claims := &knowledge.Claims{Queries: dbgen.New(a.db), CheckSecrets: checkNoSecrets, ValidID: syncUUIDPattern.MatchString}
	if repo, ok := a.repos[a.project]; a.project != "" && ok {
		claims.Repo = &repo
	}
	return claims
}

func (a *App) listClaims(ctx context.Context, p Principal, origin int64, topic string, recordedAt, validAt *time.Time) (claimsListResponse, error) {
	return a.claims().ListClaims(ctx, deskkit.Principal(p), origin, topic, recordedAt, validAt)
}

func (a *App) addClaimEvidence(ctx context.Context, p Principal, id string, req claimEvidenceCreateRequest) (claimEvidenceRecord, error) {
	return a.claims().AddClaimEvidence(ctx, deskkit.Principal(p), id, req)
}

// Claim writes share Desk's command reservation and replay semantics.
func claimCommand[T any](a *App) knowledge.ClaimCommand[T] {
	return func(ctx context.Context, operation, id string, payload any, apply func() (T, bool, error)) (T, error) {
		return executeIdempotent(ctx, a, "developer", operation, id, payload, apply)
	}
}

func (a *App) registerClaimsAPI(api huma.API) {
	handlers := knowledge.ClaimHandlers{
		Claims:   a.claims,
		Create:   claimCommand[claimView](a),
		Evidence: claimCommand[claimEvidenceRecord](a),
	}
	handlers.Register(api)
}
