package knowledge

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

type ClaimCommand[T any] func(ctx context.Context, operation, id string, payload any, apply func() (T, bool, error)) (T, error)

type ClaimHandlers struct {
	Claims   func() *Claims
	Create   ClaimCommand[ClaimView]
	Evidence ClaimCommand[ClaimEvidenceRecord]
}
type claimsListInput struct {
	OriginMessageID int64  `query:"origin_message_id"`
	TopicKey        string `query:"topic_key"`
	RecordedAt      string `query:"recorded_at"`
	ValidAt         string `query:"valid_at"`
}

type claimsListOutput struct {
	Body ClaimsListResponse
}

type claimCreateInput struct {
	Body ClaimCreateRequest
}

type claimCreateOutput struct {
	Body ClaimView
}

type claimEvidenceCreateInput struct {
	ID   string `path:"id"`
	Body ClaimEvidenceCreateRequest
}

type claimEvidenceCreateOutput struct {
	Body ClaimEvidenceRecord
}

type claimDraftInput struct {
	ID   string `path:"id"`
	Body ClaimDraftRequest
}

type claimDraftOutput struct {
	Body ClaimEvidenceRecord
}

func (a ClaimHandlers) Register(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-claims",
		Method:      http.MethodGet,
		Path:        "/api/claims",
		Summary:     "List claims with per-subject computed claim_state and visible evidence",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *claimsListInput) (*claimsListOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Доступ к утверждениям запрещён.")
		}
		var recordedAt, validAt *time.Time
		if s := strings.TrimSpace(in.RecordedAt); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return nil, huma.Error400BadRequest("Некорректный формат recorded_at (ожидается RFC3339)")
			}
			recordedAt = &t
		}
		if s := strings.TrimSpace(in.ValidAt); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return nil, huma.Error400BadRequest("Некорректный формат valid_at (ожидается RFC3339)")
			}
			validAt = &t
		}
		resp, err := a.Claims().ListClaims(ctx, p, in.OriginMessageID, strings.TrimSpace(in.TopicKey), recordedAt, validAt)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &claimsListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-claim",
		Method:       http.MethodPost,
		Path:         "/api/claims",
		Summary:      "Create an immutable claim linked to an optional origin message",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *claimCreateInput) (*claimCreateOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Создание утверждений доступно только оператору.")
		}
		cmdID := in.Body.CommandID
		hashPayload := in.Body
		hashPayload.CommandID = ""
		res, err := a.Create(ctx, "claim_create", cmdID, hashPayload, func() (ClaimView, bool, error) {
			v, err := a.Claims().CreateClaim(ctx, p, in.Body)
			return v, false, err
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &claimCreateOutput{Body: res}, nil
	})

	a.registerClaimEvidenceAPI(api)
}

func (a ClaimHandlers) registerClaimEvidenceAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-claim-evidence",
		Method:       http.MethodPost,
		Path:         "/api/claims/{id}/evidence",
		Summary:      "Append an immutable evidence record (observation, attestation, decision) to a claim",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *claimEvidenceCreateInput) (*claimEvidenceCreateOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Добавление оснований утверждения доступно только оператору.")
		}
		cmdID := in.Body.CommandID
		hashPayload := struct {
			ID   string
			Body ClaimEvidenceCreateRequest
		}{ID: in.ID, Body: in.Body}
		hashPayload.Body.CommandID = ""
		res, err := a.Evidence(ctx, "claim_evidence", cmdID, hashPayload, func() (ClaimEvidenceRecord, bool, error) {
			ev, err := a.Claims().AddClaimEvidence(ctx, p, in.ID, in.Body)
			return ev, false, err
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &claimEvidenceCreateOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-claim-draft",
		Method:       http.MethodPost,
		Path:         "/api/claims/{id}/draft",
		Summary:      "Idempotently promote a claim into a criterion draft (plan, openspec, adr) without mutating active plans",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *claimDraftInput) (*claimDraftOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Перенос утверждения в черновик критерия доступен только оператору.")
		}
		cmdID := in.Body.CommandID
		hashPayload := struct {
			ID   string
			Body ClaimDraftRequest
		}{ID: in.ID, Body: in.Body}
		hashPayload.Body.CommandID = ""
		res, err := a.Evidence(ctx, "claim_draft", cmdID, hashPayload, func() (ClaimEvidenceRecord, bool, error) {
			ev, err := a.Claims().CreateClaimCriterionDraft(ctx, p, in.ID, in.Body)
			return ev, false, err
		})
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &claimDraftOutput{Body: res}, nil
	})
}
