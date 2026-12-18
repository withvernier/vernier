package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

type claimCreateRequest struct {
	CommandID       string          `json:"command_id,omitempty"`
	Statement       string          `json:"statement"`
	OriginMessageID *int64          `json:"origin_message_id,omitempty"`
	SourceLocator   json.RawMessage `json:"source_locator,omitempty"`
	Scope           json.RawMessage `json:"scope,omitempty"`
	TopicKey        string          `json:"topic_key,omitempty"`
	Confidentiality string          `json:"confidentiality,omitempty"`
}

type claimEvidenceCreateRequest struct {
	CommandID       string          `json:"command_id,omitempty"`
	Kind            string          `json:"kind"`
	Relation        string          `json:"relation"`
	SourceRef       json.RawMessage `json:"source_ref,omitempty"`
	Confidentiality string          `json:"confidentiality,omitempty"`
	InputDigest     string          `json:"input_digest,omitempty"`
	ValidFrom       *time.Time      `json:"valid_from,omitempty"`
	ValidUntil      *time.Time      `json:"valid_until,omitempty"`
	SupersedesID    string          `json:"supersedes_id,omitempty"`
}

type claimDraftRequest struct {
	CommandID string `json:"command_id,omitempty"`
	Target    string `json:"target"` // plan | openspec | adr
	TaskID    string `json:"task_id,omitempty"`
	Part      string `json:"part,omitempty"`
	Note      string `json:"note,omitempty"`
}

type claimsListInput struct {
	OriginMessageID int64  `query:"origin_message_id"`
	TopicKey        string `query:"topic_key"`
	RecordedAt      string `query:"recorded_at"`
	ValidAt         string `query:"valid_at"`
}

type claimsListOutput struct {
	Body claimsListResponse
}

type claimCreateInput struct {
	Body claimCreateRequest
}

type claimCreateOutput struct {
	Body claimView
}

type claimEvidenceCreateInput struct {
	ID   string `path:"id"`
	Body claimEvidenceCreateRequest
}

type claimEvidenceCreateOutput struct {
	Body claimEvidenceRecord
}

type claimDraftInput struct {
	ID   string `path:"id"`
	Body claimDraftRequest
}

type claimDraftOutput struct {
	Body claimEvidenceRecord
}

func (a *App) registerClaimsAPI(api huma.API) {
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
		p := principalFromContext(ctx)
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
		resp, err := a.listClaims(ctx, p, in.OriginMessageID, strings.TrimSpace(in.TopicKey), recordedAt, validAt)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &claimsListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-claim",
		Method:       http.MethodPost,
		Path:         "/api/claims",
		Summary:      "Create an immutable claim linked to an optional origin message",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *claimCreateInput) (*claimCreateOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Создание утверждений доступно только оператору.")
		}
		cmdID := in.Body.CommandID
		hashPayload := in.Body
		hashPayload.CommandID = ""
		res, err := executeIdempotent(ctx, a, "developer", "claim_create", cmdID, hashPayload, func() (claimView, bool, error) {
			v, err := a.createClaim(ctx, p, in.Body)
			return v, false, err
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &claimCreateOutput{Body: res}, nil
	})

	a.registerClaimEvidenceAPI(api)
}

func (a *App) registerClaimEvidenceAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-claim-evidence",
		Method:       http.MethodPost,
		Path:         "/api/claims/{id}/evidence",
		Summary:      "Append an immutable evidence record (observation, attestation, decision) to a claim",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *claimEvidenceCreateInput) (*claimEvidenceCreateOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Добавление оснований утверждения доступно только оператору.")
		}
		cmdID := in.Body.CommandID
		hashPayload := struct {
			ID   string
			Body claimEvidenceCreateRequest
		}{ID: in.ID, Body: in.Body}
		hashPayload.Body.CommandID = ""
		res, err := executeIdempotent(ctx, a, "developer", "claim_evidence", cmdID, hashPayload, func() (claimEvidenceRecord, bool, error) {
			ev, err := a.addClaimEvidence(ctx, p, in.ID, in.Body)
			return ev, false, err
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &claimEvidenceCreateOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-claim-draft",
		Method:       http.MethodPost,
		Path:         "/api/claims/{id}/draft",
		Summary:      "Idempotently promote a claim into a criterion draft (plan, openspec, adr) without mutating active plans",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *claimDraftInput) (*claimDraftOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() {
			return nil, huma.Error403Forbidden("Перенос утверждения в черновик критерия доступен только оператору.")
		}
		cmdID := in.Body.CommandID
		hashPayload := struct {
			ID   string
			Body claimDraftRequest
		}{ID: in.ID, Body: in.Body}
		hashPayload.Body.CommandID = ""
		res, err := executeIdempotent(ctx, a, "developer", "claim_draft", cmdID, hashPayload, func() (claimEvidenceRecord, bool, error) {
			ev, err := a.createClaimCriterionDraft(ctx, p, in.ID, in.Body)
			return ev, false, err
		})
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &claimDraftOutput{Body: res}, nil
	})
}
