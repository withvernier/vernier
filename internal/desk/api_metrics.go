package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"vernier/internal/desk/observability"
)

func init() {
	RegisterFeatureAPI("optimization-metrics", registerOptimizationMetricsAPI)
	RegisterFeatureMux("optimization-metrics-otel", registerOptimizationMetricsOtelMux)
	roles := []PrincipalRole{RoleOperator, RoleAgent}
	RegisterRouteACL(RouteACLRule{Method: http.MethodPost, Path: "/api/telemetry/event", AllowedRoles: roles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/metrics/optimization", AllowedRoles: roles})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: "/api/metrics/otel", AllowedRoles: roles})
}

// HarnessEventIngestRequest is the payload for POST /api/telemetry/event.
type HarnessEventIngestRequest struct {
	OccurredAt    string         `json:"occurred_at,omitempty" doc:"Optional RFC3339 timestamp; defaults to server UTC now"`
	ProjectKey    string         `json:"project_key,omitempty" doc:"Optional project key; defaults to current desk project"`
	TaskKey       string         `json:"task_key,omitempty" doc:"Task key such as VRN-388"`
	PartKey       string         `json:"part_key,omitempty" doc:"Plan part key such as R1"`
	RunID         int64          `json:"run_id,omitempty" doc:"Optional work_run id"`
	DispatchID    int64          `json:"dispatch_id,omitempty" doc:"Optional coordinator_dispatch id"`
	RunnerProfile string         `json:"runner_profile,omitempty" doc:"Runner profile identifier (claude, agy, codex)"`
	SkillSHA      string         `json:"skill_sha,omitempty" doc:"SHA-256 of embedded skills/vernier tree; defaults to current"`
	Kind          string         `json:"kind" doc:"Event category: cli_error, cli_retry, hook_block, context_fetch, search_query, eval_run"`
	Code          string         `json:"code,omitempty" doc:"Rule ID or structured error code"`
	Target        string         `json:"target,omitempty" doc:"Target command, hook, or path"`
	DurationMS    int64          `json:"duration_ms,omitempty" doc:"Elapsed duration in milliseconds"`
	Bytes         int64          `json:"bytes,omitempty" doc:"Context/search payload volume in bytes"`
	IsFirstError  bool           `json:"is_first_error,omitempty" doc:"Marks root-cause error in a failure cascade"`
	Meta          map[string]any `json:"meta,omitempty" doc:"Optional structured metadata object (<= 4 KiB)"`
}

// HarnessEventIngestResponse acknowledges non-blocking telemetry event ingest.
type HarnessEventIngestResponse struct {
	Accepted   bool   `json:"accepted"`
	Queued     bool   `json:"queued"`
	Dropped    bool   `json:"dropped,omitempty"`
	SkillSHA   string `json:"skill_sha"`
	OccurredAt string `json:"occurred_at"`
}

type harnessEventIngestInput struct {
	Body HarnessEventIngestRequest
}

type harnessEventIngestOutput struct {
	Body HarnessEventIngestResponse
}

type optimizationMetricsInput struct {
	Window string `query:"window" required:"false" default:"7d" doc:"Aggregation window: 24h, 7d, 30d, or all"`
}

type optimizationMetricsOutput struct {
	Body observability.OptimizationMetricsResponse
}

func registerOptimizationMetricsAPI(api huma.API, a *App) {
	huma.Register(api, huma.Operation{
		OperationID:   "post-telemetry-event",
		Method:        http.MethodPost,
		Path:          "/api/telemetry/event",
		Summary:       "Non-blocking ingest for CLI/hook friction, context volume, and harness telemetry events",
		DefaultStatus: http.StatusAccepted,
		MaxBodyBytes:  maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(_ context.Context, in *harnessEventIngestInput) (*harnessEventIngestOutput, error) {
		resp, err := a.ingestHarnessEvent(in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &harnessEventIngestOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-optimization-metrics",
		Method:      http.MethodGet,
		Path:        "/api/metrics/optimization",
		Summary:     "Read harness & skill optimization metrics (FPY, cycle time, runner economics, friction, path contention, skill_sha)",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *optimizationMetricsInput) (*optimizationMetricsOutput, error) {
		resp, err := a.buildOptimizationMetrics(ctx, in.Window)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &optimizationMetricsOutput{Body: resp}, nil
	})
}

func registerOptimizationMetricsOtelMux(mux *http.ServeMux, a *App) {
	mux.HandleFunc("GET /api/metrics/otel", a.handleOTelMetricsExport)
}
