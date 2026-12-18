package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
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

// FirstPassYieldStats summarizes review and dispatch first-pass success rates.
type FirstPassYieldStats struct {
	TotalPartsDecided  int64   `json:"total_parts_decided"`
	FirstPassApproved  int64   `json:"first_pass_approved"`
	ReturnedFirstPass  int64   `json:"returned_first_pass"`
	FirstPassYieldPct  float64 `json:"first_pass_yield_pct"`
	DispatchesTotal    int64   `json:"dispatches_total"`
	DispatchesComplete int64   `json:"dispatches_completed"`
	DispatchesFailed   int64   `json:"dispatches_failed"`
	DispatchesActive   int64   `json:"dispatches_active"`
	DispatchSuccessPct float64 `json:"dispatch_success_pct"`
}

// CycleTimePhaseStats holds sample count and latency percentiles in milliseconds.
type CycleTimePhaseStats struct {
	Samples int64 `json:"samples"`
	AvgMS   int64 `json:"avg_ms"`
	P50MS   int64 `json:"p50_ms"`
	P95MS   int64 `json:"p95_ms"`
}

// CycleTimeBreakdown decomposes end-to-end latency across queue, agent, eval, and human review.
type CycleTimeBreakdown struct {
	Queue      CycleTimePhaseStats `json:"queue"`
	Agent      CycleTimePhaseStats `json:"agent"`
	Eval       CycleTimePhaseStats `json:"eval"`
	Human      CycleTimePhaseStats `json:"human"`
	TotalAvgMS int64               `json:"total_avg_ms"`
}

// RunnerEconomicsRow captures cost, token, cache, and completion metrics per runner_profile.
type RunnerEconomicsRow struct {
	RunnerProfile       string  `json:"runner_profile"`
	Runs                int64   `json:"runs"`
	Completed           int64   `json:"completed"`
	Failed              int64   `json:"failed"`
	TokensIn            int64   `json:"tokens_in"`
	TokensOut           int64   `json:"tokens_out"`
	CachedTokens        int64   `json:"cached_tokens"`
	CacheHitRatioPct    float64 `json:"cache_hit_ratio_pct"`
	CostUSD             float64 `json:"cost_usd"`
	AvgDurationMS       int64   `json:"avg_duration_ms"`
	CostPerCompletedUSD float64 `json:"cost_per_completed_usd"`
}

// FrictionRow represents one top CLI or hook friction bucket.
type FrictionRow struct {
	Kind             string `json:"kind"`
	Code             string `json:"code"`
	Target           string `json:"target"`
	Events           int64  `json:"events"`
	FirstErrorEvents int64  `json:"first_error_events"`
	AvgDurationMS    int64  `json:"avg_duration_ms"`
	TotalBytes       int64  `json:"total_bytes"`
}

// FrictionSummary holds window-wide friction and context volume totals.
type FrictionSummary struct {
	TotalEvents       int64 `json:"total_events"`
	FirstErrorEvents  int64 `json:"first_error_events"`
	ContextBytesTotal int64 `json:"context_bytes_total"`
}

// PathContentionRow identifies a frequently contended file path across dispatches.
type PathContentionRow struct {
	Path             string `json:"path"`
	Dispatches       int64  `json:"dispatches"`
	Tasks            int64  `json:"tasks"`
	FailedDispatches int64  `json:"failed_dispatches"`
}

// SkillVersionRow compares effectiveness and token economics across skill_sha versions.
type SkillVersionRow struct {
	SkillSHA         string  `json:"skill_sha"`
	SkillSHAShort    string  `json:"skill_sha_short"`
	IsCurrent        bool    `json:"is_current"`
	Dispatches       int64   `json:"dispatches"`
	Completed        int64   `json:"completed"`
	Failed           int64   `json:"failed"`
	SuccessRatePct   float64 `json:"success_rate_pct"`
	Runs             int64   `json:"runs"`
	TokensIn         int64   `json:"tokens_in"`
	TokensOut        int64   `json:"tokens_out"`
	CachedTokens     int64   `json:"cached_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	AvgDurationMS    int64   `json:"avg_duration_ms"`
	FrictionEvents   int64   `json:"friction_events"`
	FirstErrorEvents int64   `json:"first_error_events"`
	LastSeenAt       string  `json:"last_seen_at,omitempty"`
}

// ReturnCodeBreakdown aggregates Desk return reasons by structured code.
type ReturnCodeBreakdown struct {
	Total         int64 `json:"total"`
	L4MissingCmd  int64 `json:"l4_missing_cmd"`
	L4CheckFailed int64 `json:"l4_check_failed"`
	L4DirtyEval   int64 `json:"l4_dirty_eval"`
	ReviewReturn  int64 `json:"review_return"`
}

// StageLatencyStats holds sample count and p50/p90 latency in milliseconds for one Desk lifecycle transition.
type StageLatencyStats struct {
	Samples int64 `json:"samples"`
	P50MS   int64 `json:"p50_ms"`
	P90MS   int64 `json:"p90_ms"`
}

// StageLatencyBreakdown summarizes Desk lifecycle transition delays from authoritative Desk timestamps.
type StageLatencyBreakdown struct {
	CreatedToApproved   StageLatencyStats `json:"created_to_approved"`
	ApprovedToSubmitted StageLatencyStats `json:"approved_to_submitted"`
	SubmittedToDecided  StageLatencyStats `json:"submitted_to_decided"`
	DecidedToMerged     StageLatencyStats `json:"decided_to_merged"`
}

// OptimizationMetricsResponse is the typed payload of GET /api/metrics/optimization.
type OptimizationMetricsResponse struct {
	Window            string               `json:"window"`
	From              string               `json:"from"`
	To                string               `json:"to"`
	CurrentSkillSHA   string               `json:"current_skill_sha"`
	GeneratedAt       string               `json:"generated_at"`
	FirstPassYield    FirstPassYieldStats  `json:"first_pass_yield"`
	CycleTime         CycleTimeBreakdown   `json:"cycle_time"`
	RunnerEconomics   []RunnerEconomicsRow `json:"runner_economics"`
	FrictionSummary   FrictionSummary      `json:"friction_summary"`
	TopFriction       []FrictionRow        `json:"top_friction"`
	TopPathContention []PathContentionRow   `json:"top_path_contention"`
	SkillVersions     []SkillVersionRow     `json:"skill_versions"`
	ReturnCodes       ReturnCodeBreakdown   `json:"return_codes"`
	StageLatencies    StageLatencyBreakdown `json:"stage_latencies"`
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
	Body OptimizationMetricsResponse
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
