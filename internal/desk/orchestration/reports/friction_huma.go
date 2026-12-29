package reports

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/observability"
)

// AgentFrictionListResponse is the agent-safe list payload for GET /api/agent/friction.
type AgentFrictionListResponse struct {
	Reports []observability.AgentFrictionReportView `json:"reports"`
	Count   int                                     `json:"count"`
}

// OperatorFrictionListResponse is the operator list payload for GET /api/coordinator/friction.
type OperatorFrictionListResponse struct {
	Reports []observability.OperatorFrictionReportView `json:"reports"`
	Count   int                                        `json:"count"`
}

type frictionSubmitInput struct {
	RawBody []byte `contentType:"application/json"`
}

type frictionSubmitOutput struct {
	Body observability.AgentFrictionSubmitResponse
}

type frictionListInput struct {
	Status              string `query:"status" doc:"Filter by status (open, triaged, resolved, wontfix)"`
	Category            string `query:"category" doc:"Filter by friction category"`
	Severity            string `query:"severity" doc:"Filter by severity (low, med, high)"`
	Task                string `query:"task" doc:"Filter by task key"`
	CorroborationStatus string `query:"corroboration_status" doc:"Filter by corroboration status (operator-only)"`
	SkillSHA            string `query:"skill_sha" doc:"Filter by skill SHA"`
	Limit               string `query:"limit" doc:"Maximum number of reports (1..200)"`
}

type agentFrictionListOutput struct {
	Body any
}

type operatorFrictionListOutput struct {
	Body OperatorFrictionListResponse
}

func newFrictionHandler(deps FrictionMuxDeps) *observability.FrictionHandler {
	var db dbgen.DBTX
	if deps.Metrics != nil {
		db = deps.Metrics.DB
	}
	return &observability.FrictionHandler{
		Metrics:    deps.Metrics,
		CheckTaint: (Friction{ResolveTask: deps.ResolveTask, DB: db}).CheckTaint,
		Publish:    deps.Publish,
	}
}

// RegisterFrictionAPI mounts the agent and coordinator friction JSON endpoints on Huma v2.
func RegisterFrictionAPI(api huma.API, deps FrictionMuxDeps) {
	handler := newFrictionHandler(deps)
	submitReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "submit-agent-friction",
		Method:           http.MethodPost,
		Path:             "/api/agent/friction",
		Summary:          "Submit an agent friction report",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		RequestBody:      submitReqBody,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusRequestEntityTooLarge,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *frictionSubmitInput) (*frictionSubmitOutput, error) {
		rec := invokeHTTPHandler(ctx, http.MethodPost, "/api/agent/friction", nil, in.RawBody, handler.Submit)
		if rec.status >= http.StatusBadRequest {
			return nil, problemErrorFromBuffer(rec)
		}
		var out observability.AgentFrictionSubmitResponse
		if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &frictionSubmitOutput{Body: out}, nil
	})
	submitReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[observability.FrictionSubmitRequest](), true, "FrictionSubmitRequest")
	submitReqBody.Required = false

	agentRespSchema := api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[AgentFrictionListResponse](), true, "AgentFrictionListResponse")
	huma.Register(api, huma.Operation{
		OperationID: "list-agent-friction",
		Method:      http.MethodGet,
		Path:        "/api/agent/friction",
		Summary:     "List friction reports for agents (corroboration telemetry hidden for non-operators)",
		Responses: map[string]*huma.Response{
			"200": {
				Description: "OK",
				Content: map[string]*huma.MediaType{
					"application/json": {Schema: agentRespSchema},
				},
			},
		},
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *frictionListInput) (*agentFrictionListOutput, error) {
		rec := invokeHTTPHandler(ctx, http.MethodGet, "/api/agent/friction", frictionQueryValues(in), nil, handler.List)
		if rec.status >= http.StatusBadRequest {
			return nil, problemErrorFromBuffer(rec)
		}
		if deskkit.PrincipalFromContext(ctx).IsOperator() {
			var out OperatorFrictionListResponse
			if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
				return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
			}
			return &agentFrictionListOutput{Body: out}, nil
		}
		var out AgentFrictionListResponse
		if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &agentFrictionListOutput{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-coordinator-friction",
		Method:      http.MethodGet,
		Path:        "/api/coordinator/friction",
		Summary:     "List friction reports with corroboration telemetry (operator-only)",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *frictionListInput) (*operatorFrictionListOutput, error) {
		rec := invokeHTTPHandler(ctx, http.MethodGet, "/api/coordinator/friction", frictionQueryValues(in), nil, handler.List)
		if rec.status >= http.StatusBadRequest {
			return nil, problemErrorFromBuffer(rec)
		}
		var out OperatorFrictionListResponse
		if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
			return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
		}
		return &operatorFrictionListOutput{Body: out}, nil
	})
}

func frictionQueryValues(in *frictionListInput) url.Values {
	q := url.Values{}
	for k, v := range map[string]string{
		"status":               in.Status,
		"category":             in.Category,
		"severity":             in.Severity,
		"task":                 in.Task,
		"corroboration_status": in.CorroborationStatus,
		"skill_sha":            in.SkillSHA,
		"limit":                in.Limit,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q
}

type bufferResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *bufferResponseWriter) Header() http.Header         { return b.header }
func (b *bufferResponseWriter) WriteHeader(statusCode int)  { b.status = statusCode }
func (b *bufferResponseWriter) Write(p []byte) (int, error) { return b.body.Write(p) }

func invokeHTTPHandler(ctx context.Context, method, path string, query url.Values, body []byte, fn http.HandlerFunc) *bufferResponseWriter {
	target := path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, _ := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	rec := &bufferResponseWriter{header: make(http.Header), status: http.StatusOK}
	fn(rec, req)
	return rec
}

func problemErrorFromBuffer(rec *bufferResponseWriter) error {
	var prob struct {
		Detail string `json:"detail"`
		Error  string `json:"error"`
	}
	_ = json.Unmarshal(rec.body.Bytes(), &prob)
	detail := prob.Detail
	if detail == "" {
		detail = prob.Error
	}
	if detail == "" {
		detail = http.StatusText(rec.status)
	}
	return huma.NewError(rec.status, detail)
}
