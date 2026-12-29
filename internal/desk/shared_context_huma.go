package desk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

type sharedContextRawQueryKey struct{}

type pinnedBriefResponse struct {
	Briefs []knowledge.PinnedBrief `json:"briefs"`
}

// SharedContextProvenance mirrors rag.Provenance under a distinct OpenAPI schema name
// so it does not collide with runtimeconfig.Provenance in the Huma schema registry.
type SharedContextProvenance struct {
	Source          string              `json:"source,omitempty"`
	TrustLevel      rag.TrustLevel      `json:"trust_level"`
	Endorsed        bool                `json:"endorsed"`
	EndorsedBy      string              `json:"endorsed_by,omitempty"`
	Confidentiality rag.Confidentiality `json:"confidentiality,omitempty"`
	Origin          rag.Origin          `json:"origin,omitempty"`
	DeliveredBy     string              `json:"delivered_by,omitempty"`
}

// SharedContextInputView mirrors knowledge.SharedContextInput for OpenAPI generation.
type SharedContextInputView struct {
	knowledge.SharedContextAnchor
	Provenance SharedContextProvenance `json:"provenance"`
}

// PinnedBriefView mirrors knowledge.PinnedBrief for OpenAPI generation.
type PinnedBriefView struct {
	ProjectID     string                       `json:"project_id"`
	Scope         knowledge.SharedContextScope `json:"scope"`
	Anchor        knowledge.SharedContextAnchor `json:"anchor"`
	Provenance    SharedContextProvenance      `json:"provenance"`
	DerivedFrom   []SharedContextInputView     `json:"derived_from,omitempty"`
	Status        knowledge.SharedContextStatus `json:"status"`
	ActorID       string                       `json:"actor_id,omitempty"`
	RunID         int64                        `json:"run_id,omitempty"`
	ValidFrom     time.Time                    `json:"valid_from"`
	ValidTo       *time.Time                   `json:"valid_to,omitempty"`
	RecordedAt    time.Time                    `json:"recorded_at"`
	SupersededAt  *time.Time                   `json:"superseded_at,omitempty"`
	InvalidatedAt *time.Time                   `json:"invalidated_at,omitempty"`
	Revision      int64                        `json:"revision"`
	Body          string                       `json:"body"`
}

// PinnedBriefListResponse is returned by GET /api/shared-context/brief.
type PinnedBriefListResponse struct {
	Briefs []PinnedBriefView `json:"briefs"`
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

type getPinnedBriefInput struct {
	ProjectID string `query:"project_id" doc:"Optional project ID assertion matching the active Desk"`
	Scope     string `query:"scope" doc:"Brief scope: global, plan, worker, or chief"`
}

type getPinnedBriefOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         PinnedBriefListResponse
}

type putPinnedBriefInput struct {
	ProjectID string `query:"project_id" doc:"Optional project ID assertion matching the active Desk"`
	RawBody   []byte `contentType:"application/json"`
}

type putPinnedBriefOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         pinnedBriefReceipt
}

func sharedContextMiddleware(ctx huma.Context, next func(huma.Context)) {
	ctx.SetHeader("Cache-Control", "no-store")
	u := ctx.URL()
	next(huma.WithValue(ctx, sharedContextRawQueryKey{}, u.RawQuery))
}

func registerSharedContextAPI(api huma.API, a *App) {
	errs := []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusConflict,
		http.StatusServiceUnavailable,
		http.StatusInternalServerError,
	}
	huma.Register(api, huma.Operation{
		OperationID: "get-shared-context-brief",
		Method:      http.MethodGet,
		Path:        "/api/shared-context/brief",
		Summary:     "Read the latest active pinned shared-context brief snapshot for a scope",
		Middlewares: huma.Middlewares{sharedContextMiddleware},
		Errors:      errs,
	}, func(ctx context.Context, _ *getPinnedBriefInput) (*getPinnedBriefOutput, error) {
		rawQuery, _ := ctx.Value(sharedContextRawQueryKey{}).(string)
		project, params, err := pinnedBriefProjectContext(a, rawQuery)
		if err != nil {
			return nil, err
		}
		scope := knowledge.SharedContextGlobal
		if asserted, present := params["scope"]; present {
			if len(asserted) != 1 || !validPinnedBriefScope(knowledge.SharedContextScope(asserted[0])) {
				return nil, huma.Error400BadRequest("Invalid pinned brief scope.")
			}
			scope = knowledge.SharedContextScope(asserted[0])
		}
		provider := knowledge.NewLocalPG17Provider(a.db)
		briefs, err := provider.RecallPinnedBriefSnapshot(ctx, knowledge.SharedContextQuery{
			ProjectID: project, Scope: scope,
		})
		if err != nil {
			return nil, pinnedBriefHumaError(err)
		}
		views := make([]PinnedBriefView, 0, len(briefs))
		for _, b := range briefs {
			views = append(views, mapPinnedBriefView(b))
		}
		return &getPinnedBriefOutput{
			CacheControl: "no-store",
			Body:         PinnedBriefListResponse{Briefs: views},
		}, nil
	})

	updateReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "put-shared-context-brief",
		Method:           http.MethodPut,
		Path:             "/api/shared-context/brief",
		Summary:          "Author a versioned replacement for a pinned shared-context brief slice",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Middlewares:      huma.Middlewares{sharedContextMiddleware},
		RequestBody:      updateReqBody,
		Errors:           errs,
	}, func(ctx context.Context, in *putPinnedBriefInput) (*putPinnedBriefOutput, error) {
		rawQuery, _ := ctx.Value(sharedContextRawQueryKey{}).(string)
		project, _, err := pinnedBriefProjectContext(a, rawQuery)
		if err != nil {
			return nil, err
		}
		if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
			return nil, pinnedBriefHumaError(knowledge.ErrSharedContextAccess)
		}
		update, err := decodePinnedBriefUpdateBytes(in.RawBody)
		if err != nil {
			return nil, err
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
				return nil, pinnedBriefHumaError(err)
			}
			return nil, huma.Error400BadRequest(err.Error())
		}
		if err := knowledge.NewLocalPG17Provider(a.db).Retain(ctx, write); err != nil {
			return nil, pinnedBriefHumaError(err)
		}
		return &putPinnedBriefOutput{
			CacheControl: "no-store",
			Body:         pinnedBriefReceipt{Scope: update.Scope, Revision: revision},
		}, nil
	})
	updateReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[pinnedBriefUpdate](), true, "PinnedBriefUpdate")
	updateReqBody.Required = false
}

func pinnedBriefProjectContext(a *App, rawQuery string) (string, url.Values, error) {
	project := projectIDForIdentity(a)
	if a == nil || a.db == nil || project == "" {
		return "", nil, huma.Error503ServiceUnavailable("Pinned brief storage is unavailable.")
	}
	params, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", nil, huma.Error400BadRequest("Invalid query string.")
	}
	if asserted, present := params["project_id"]; present && (len(asserted) != 1 || asserted[0] != project) {
		return "", nil, huma.Error403Forbidden("Requested project does not match this Desk.")
	}
	return project, params, nil
}

func decodePinnedBriefUpdateBytes(raw []byte) (pinnedBriefUpdate, error) {
	var update pinnedBriefUpdate
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&update); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return update, huma.Error400BadRequest("Expected a single pinned brief update with scope, expected_revision, body and optional confidentiality.")
	}
	if !validPinnedBriefScope(update.Scope) || update.ExpectedRevision == nil ||
		*update.ExpectedRevision < 0 || *update.ExpectedRevision == math.MaxInt64 || strings.ContainsRune(update.Body, 0) {
		return update, huma.Error400BadRequest("Invalid pinned brief scope, revision or body.")
	}
	if update.Confidentiality == "" {
		update.Confidentiality = rag.ConfidentialityPublic
	}
	return update, nil
}

func validPinnedBriefScope(scope knowledge.SharedContextScope) bool {
	switch scope {
	case knowledge.SharedContextGlobal, knowledge.SharedContextPlan, knowledge.SharedContextWorker, knowledge.SharedContextChief:
		return true
	default:
		return false
	}
}

func mapSharedContextProvenance(p rag.Provenance) SharedContextProvenance {
	return SharedContextProvenance{
		Source:          p.Source,
		TrustLevel:      p.TrustLevel,
		Endorsed:        p.Endorsed,
		EndorsedBy:      p.EndorsedBy,
		Confidentiality: p.Confidentiality,
		Origin:          p.Origin,
		DeliveredBy:     p.DeliveredBy,
	}
}

func mapPinnedBriefView(b knowledge.PinnedBrief) PinnedBriefView {
	var derived []SharedContextInputView
	if len(b.DerivedFrom) > 0 {
		derived = make([]SharedContextInputView, 0, len(b.DerivedFrom))
		for _, d := range b.DerivedFrom {
			derived = append(derived, SharedContextInputView{
				SharedContextAnchor: d.SharedContextAnchor,
				Provenance:          mapSharedContextProvenance(d.Provenance),
			})
		}
	}
	return PinnedBriefView{
		ProjectID:     b.ProjectID,
		Scope:         b.Scope,
		Anchor:        b.Anchor,
		Provenance:    mapSharedContextProvenance(b.Provenance),
		DerivedFrom:   derived,
		Status:        b.Status,
		ActorID:       b.ActorID,
		RunID:         b.RunID,
		ValidFrom:     b.ValidFrom,
		ValidTo:       b.ValidTo,
		RecordedAt:    b.RecordedAt,
		SupersededAt:  b.SupersededAt,
		InvalidatedAt: b.InvalidatedAt,
		Revision:      b.Revision,
		Body:          b.Body,
	}
}

func pinnedBriefHumaError(err error) error {
	switch {
	case errors.Is(err, knowledge.ErrSharedContextAccess), errors.Is(err, rag.ErrProvenanceDenied):
		return huma.Error403Forbidden("Pinned brief access or provenance denied.")
	case errors.Is(err, knowledge.ErrPinnedBriefRevisionConflict):
		return huma.Error409Conflict("Pinned brief revision has changed.")
	case errors.Is(err, knowledge.ErrSharedContextStaleInput):
		return huma.Error409Conflict("Pinned brief source is stale.")
	default:
		return huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
}
