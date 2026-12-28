package artifacts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

// CreateRequest is the JSON request body for POST /api/review-artifacts.
type CreateRequest = createRequest

// ListResponse is the JSON response body for GET /api/review-artifacts.
type ListResponse struct {
	Artifacts []Record `json:"artifacts"`
}

type createArtifactInput struct {
	RawBody []byte `contentType:"application/json"`
}

type createArtifactOutput struct {
	Body Record
}

type listArtifactsInput struct {
	RequestID string `query:"request_id" doc:"Review request ID"`
	RunID     string `query:"run_id" doc:"Work run ID"`
}

type listArtifactsOutput struct {
	Body ListResponse
}

// RegisterAPI mounts JSON review-artifact CRUD endpoints on the Huma v2 router.
// Binary content streaming (GET /api/review-artifacts/{id}/content) remains on ServeMux.
func RegisterAPI(api huma.API, resolve func() *Service) {
	reqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "create-review-artifact",
		Method:           http.MethodPost,
		Path:             "/api/review-artifacts",
		Summary:          "Upload and persist a review evidence artifact",
		MaxBodyBytes:     MaxRequestBytes,
		SkipValidateBody: true,
		RequestBody:      reqBody,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusRequestEntityTooLarge,
			http.StatusTooManyRequests,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *createArtifactInput) (*createArtifactOutput, error) {
		var svc *Service
		if resolve != nil {
			svc = resolve()
		}
		if svc == nil || svc.DB == nil {
			return nil, huma.Error503ServiceUnavailable("База данных недоступна.")
		}
		var req CreateRequest
		dec := json.NewDecoder(bytes.NewReader(in.RawBody))
		if err := dec.Decode(&req); err != nil {
			return nil, huma.Error400BadRequest("Некорректный JSON-запрос.")
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return nil, huma.Error400BadRequest("Некорректный JSON-запрос.")
		}
		validated, err := validatePayload(req)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		dto, status, errMsg := svc.Persist(ctx, validated)
		if errMsg != "" {
			return nil, huma.NewError(status, errMsg)
		}
		return &createArtifactOutput{Body: dto}, nil
	})
	reqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[CreateRequest](), true, "ReviewArtifactCreateRequest")
	reqBody.Required = false

	huma.Register(api, huma.Operation{
		OperationID: "list-review-artifacts",
		Method:      http.MethodGet,
		Path:        "/api/review-artifacts",
		Summary:     "List review artifacts for a review request or work run",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *listArtifactsInput) (*listArtifactsOutput, error) {
		var svc *Service
		if resolve != nil {
			svc = resolve()
		}
		if svc == nil || svc.DB == nil {
			return nil, huma.Error503ServiceUnavailable("База данных недоступна.")
		}
		reqID, hasReq, err := parsePositiveIDString(in.RequestID)
		if err != nil {
			return nil, huma.Error400BadRequest("Некорректный параметр request_id.")
		}
		runID, hasRun, err := parsePositiveIDString(in.RunID)
		if err != nil {
			return nil, huma.Error400BadRequest("Некорректный параметр run_id.")
		}
		if !hasReq && !hasRun {
			return nil, huma.Error400BadRequest("Укажите request_id или run_id.")
		}
		items, err := svc.listRecords(ctx, reqID, hasReq, runID)
		if err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &listArtifactsOutput{Body: ListResponse{Artifacts: items}}, nil
	})
}

func (s *Service) listRecords(ctx context.Context, reqID int64, hasReq bool, runID int64) ([]Record, error) {
	q := dbgen.New(s.DB)
	items := make([]Record, 0)
	if hasReq {
		rows, err := q.ReviewArtifactListByRequest(ctx, reqID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			items = append(items, recordFromRow(dbgen.ReviewArtifactInsertRow(row)))
		}
		return items, nil
	}
	rows, err := q.ReviewArtifactListByRun(ctx, &runID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		items = append(items, recordFromRow(dbgen.ReviewArtifactInsertRow(row)))
	}
	return items, nil
}

func parsePositiveIDString(raw string) (int64, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false, nil
	}
	val, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || val <= 0 {
		return 0, false, errors.New("invalid id")
	}
	return val, true, nil
}
