package observability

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

// RunnerEconomicsRow captures cost, token, cache, coverage, ledger, and completion metrics per runner_profile.
type RunnerEconomicsRow struct {
	RunnerProfile        string  `json:"runner_profile"`
	Runs                 int64   `json:"runs"`
	DispatchesTotal      int64   `json:"dispatches_total"`
	DispatchesStarted    int64   `json:"dispatches_started"`
	Completed            int64   `json:"completed"`
	Failed               int64   `json:"failed"`
	Stopped              int64   `json:"stopped"`
	Interrupted          int64   `json:"interrupted"`
	Active               int64   `json:"active"`
	TelemetryRuns        int64   `json:"telemetry_runs"`
	TelemetryWithTokens  int64   `json:"telemetry_with_tokens"`
	TelemetryCoveragePct float64 `json:"telemetry_coverage_pct"`
	TokensIn             int64   `json:"tokens_in"`
	TokensOut            int64   `json:"tokens_out"`
	CachedTokens         int64   `json:"cached_tokens"`
	ThinkingTokens       int64   `json:"thinking_tokens"`
	CacheHitRatioPct     float64 `json:"cache_hit_ratio_pct"`
	CostUSD              float64 `json:"cost_usd"`
	AvgDurationMS        int64   `json:"avg_duration_ms"`
	CostPerCompletedUSD  float64 `json:"cost_per_completed_usd"`
	BlindEdits           int64   `json:"blind_edits"`
	DeniedActions        int64   `json:"denied_actions"`
	TestRuns             int64   `json:"test_runs"`
	EditFailLoops        int64   `json:"edit_fail_loops"`
	UntestedRuns         int64   `json:"untested_runs"`
	AutoCompactions      int64   `json:"auto_compactions"`
	RotAborts            int64   `json:"rot_aborts"`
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

// FrictionSummary holds native friction and context totals and optional external aggregates.
type FrictionSummary struct {
	TotalEvents       int64                 `json:"total_events"`
	FirstErrorEvents  int64                 `json:"first_error_events"`
	ContextBytesTotal int64                 `json:"context_bytes_total"`
	ExternalBySource  []ExternalFrictionRow `json:"external_by_source,omitempty"`
}

// ExternalFrictionRow counts untrusted observations from one imported harness.
type ExternalFrictionRow struct {
	Source          string `json:"source"`
	Episodes        int64  `json:"episodes"`
	TestFailures    int64  `json:"test_failures"`
	ExplicitReverts int64  `json:"explicit_reverts"`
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
	Window               string                `json:"window"`
	From                 string                `json:"from"`
	To                   string                `json:"to"`
	CurrentSkillSHA      string                `json:"current_skill_sha"`
	GeneratedAt          string                `json:"generated_at"`
	TelemetryCoverage    string                `json:"telemetry_coverage"`
	TelemetryCoveragePct float64               `json:"telemetry_coverage_pct"`
	FirstPassYield       FirstPassYieldStats   `json:"first_pass_yield"`
	CycleTime            CycleTimeBreakdown    `json:"cycle_time"`
	RunnerEconomics      []RunnerEconomicsRow  `json:"runner_economics"`
	FrictionSummary      FrictionSummary       `json:"friction_summary"`
	TopFriction          []FrictionRow         `json:"top_friction"`
	TopPathContention    []PathContentionRow   `json:"top_path_contention"`
	SkillVersions        []SkillVersionRow     `json:"skill_versions"`
	ReturnCodes          ReturnCodeBreakdown   `json:"return_codes"`
	StageLatencies       StageLatencyBreakdown `json:"stage_latencies"`
	WaveEconomics        *WaveEconomicsReport    `json:"wave_economics,omitempty"`
	TokenWasteBreakdown  *TokenWasteBreakdown    `json:"token_waste_breakdown,omitempty"`
	Attention            *AttentionMetricsReport `json:"attention,omitempty"`
}
