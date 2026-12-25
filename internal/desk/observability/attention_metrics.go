package observability

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
)

const (
	maxPromAttentionProjectCardinality = 16
	maxPromAttentionWaveCardinality    = 16
	maxPromAttentionPolicyCardinality  = 16
	maxPromAttentionOutcomeCardinality = 16
)

var (
	attentionQueueStatuses    = []string{"pending", "claimed", "routing", "waiting_worker", "waiting_approval", "deferred"}
	attentionTerminalStatuses = []string{"replied", "completed", "escalated", "superseded"}
	attentionLatencyStats     = []string{"avg", "p50", "p95"}

	promAllowedAttentionQueueStatuses = map[string]bool{
		"pending": true, "claimed": true, "routing": true,
		"waiting_worker": true, "waiting_approval": true, "deferred": true,
	}
	promAllowedAttentionTerminalStatuses = map[string]bool{
		"replied": true, "completed": true, "escalated": true, "superseded": true,
	}
	promAllowedAttentionStats = map[string]bool{
		"avg": true, "p50": true, "p95": true,
	}
)

// AttentionLatencyStats summarizes machine routing latency in milliseconds.
type AttentionLatencyStats struct {
	Samples int64 `json:"samples"`
	AvgMS   int64 `json:"avg_ms"`
	P50MS   int64 `json:"p50_ms"`
	P95MS   int64 `json:"p95_ms"`
}

// AttentionMetricsSummary holds machine-only Task Attention aggregates without
// any human identifiers, presence, inbox activity, or human response timings.
type AttentionMetricsSummary struct {
	QueueDepthTotal    int64                 `json:"attention_queue_depth"`
	QueueDepthByStatus map[string]int64      `json:"attention_queue_depth_by_status"`
	OldestQueuedAgeMS  int64                 `json:"attention_oldest_queued_age_ms"`
	ExpiredClaims      int64                 `json:"attention_expired_claims"`
	RoutingLatency     AttentionLatencyStats `json:"attention_routing_latency"`
	ReclaimsTotal      int64                 `json:"attention_reclaims_total"`
	ReclaimedItems     int64                 `json:"attention_reclaimed_items"`
	OutcomesTotal      int64                 `json:"attention_outcomes_total"`
	OutcomesByStatus   map[string]int64      `json:"attention_outcomes_by_status"`
	OutcomesByKind     map[string]int64      `json:"attention_outcomes_by_kind"`
}

// AttentionScopeMetrics breaks down Task Attention aggregates by project, wave, and policy.
type AttentionScopeMetrics struct {
	Project string `json:"project"`
	WaveID  string `json:"wave_id"`
	Policy  string `json:"policy"`
	AttentionMetricsSummary
}

// AttentionMetricsReport is the Task Attention observability section of OptimizationMetricsResponse.
type AttentionMetricsReport struct {
	AttentionMetricsSummary
	ByScope []AttentionScopeMetrics `json:"by_scope"`
}

// PrometheusAttentionQueueRow holds active queue depth for one scope and status.
type PrometheusAttentionQueueRow struct {
	Project string
	Wave    string
	Policy  string
	Status  string
	Depth   int64
}

// PrometheusAttentionLatencyRow holds machine routing latency stats in milliseconds for one scope.
type PrometheusAttentionLatencyRow struct {
	Project string
	Wave    string
	Policy  string
	AvgMS   int64
	P50MS   int64
	P95MS   int64
}

// PrometheusAttentionReclaimRow holds total repeated claims for one scope.
type PrometheusAttentionReclaimRow struct {
	Project  string
	Wave     string
	Policy   string
	Reclaims int64
}

// PrometheusAttentionOutcomeRow holds total terminal outcomes for one scope, status, and outcome kind.
type PrometheusAttentionOutcomeRow struct {
	Project     string
	Wave        string
	Policy      string
	Status      string
	OutcomeKind string
	Total       int64
}

// PrometheusAttentionSnapshot holds bounded Task Attention metrics for Prometheus exposition.
type PrometheusAttentionSnapshot struct {
	QueueDepth     []PrometheusAttentionQueueRow
	RoutingLatency []PrometheusAttentionLatencyRow
	Reclaims       []PrometheusAttentionReclaimRow
	Outcomes       []PrometheusAttentionOutcomeRow
}

// attentionMetricsSQL selects strictly machine-side Task Attention state and artifact
// timestamps. Human identifiers and decision timings are excluded at collection time.
const attentionMetricsSQL = `
SELECT
	COALESCE(NULLIF(dp.repo, ''), NULLIF(i.repo, ''), a.project_id::text) AS project,
	COALESCE(awr.wave_id::text, lwr.wave_id::text, '') AS wave_id,
	COALESCE(
		cs.control_level || '_' || cs.auto_stage || '_' || cs.max_auto_risk ||
			CASE WHEN cs.chief_enabled THEN '_chief_on' ELSE '_chief_off' END,
		'default'
	) AS policy,
	a.status,
	a.attempt_count,
	a.claim_until,
	a.created_at,
	COALESCE(ac.created_at, ct.ended_at, a.completed_at) AS routed_at,
	a.completed_at,
	COALESCE(a.outcome_kind, '') AS outcome_kind
FROM task_attention a
LEFT JOIN desk_project dp ON dp.project_id = a.project_id
LEFT JOIN item i ON i.task_id = a.task_id
LEFT JOIN work_run awr ON awr.id = a.assigned_run_id
LEFT JOIN LATERAL (
	SELECT wr.wave_id
	FROM work_run wr
	WHERE wr.task_id = a.task_id
	  AND wr.wave_id IS NOT NULL
	  AND wr.started_at <= $2::timestamptz
	  AND (a.part_key IS NULL OR wr.part = a.part_key)
	ORDER BY wr.started_at DESC, wr.id DESC
	LIMIT 1
) lwr ON awr.wave_id IS NULL
LEFT JOIN coordinator_settings cs ON cs.id = 1
LEFT JOIN coordinator_action_card ac ON ac.id = a.action_card_id
LEFT JOIN coordinator_turn ct ON ct.id = a.chief_turn_id
WHERE a.created_at <= $2::timestamptz
  AND (
      $1::timestamptz IS NULL
      OR a.completed_at IS NULL
      OR a.created_at >= $1::timestamptz
      OR a.completed_at >= $1::timestamptz
      OR COALESCE(ac.created_at, ct.ended_at, a.completed_at) >= $1::timestamptz
  )
ORDER BY a.id`

type attentionRow struct {
	project      string
	waveID       string
	policy       string
	status       string
	attemptCount int32
	claimUntil   *time.Time
	createdAt    time.Time
	routedAt     *time.Time
	completedAt  *time.Time
	outcomeKind  string
}

type attentionScopeKey struct {
	project string
	waveID  string
	policy  string
}

type attentionAccumulator struct {
	summary   AttentionMetricsSummary
	latencies []int64
}

func newAttentionAccumulator() *attentionAccumulator {
	qByStatus := make(map[string]int64, len(attentionQueueStatuses))
	for _, st := range attentionQueueStatuses {
		qByStatus[st] = 0
	}
	return &attentionAccumulator{
		summary: AttentionMetricsSummary{
			QueueDepthByStatus: qByStatus,
			OutcomesByStatus:   make(map[string]int64),
			OutcomesByKind:     make(map[string]int64),
		},
	}
}

func (a *attentionAccumulator) add(row attentionRow, since, until time.Time, includeAllWindow bool) {
	status := strings.ToLower(strings.TrimSpace(row.status))
	isActive := promAllowedAttentionQueueStatuses[status]
	if isActive && !row.createdAt.After(until) {
		a.summary.QueueDepthTotal++
		a.summary.QueueDepthByStatus[status]++
		if ageMS := until.Sub(row.createdAt).Milliseconds(); ageMS > a.summary.OldestQueuedAgeMS {
			a.summary.OldestQueuedAgeMS = ageMS
		}
		if (status == "claimed" || status == "routing") && row.claimUntil != nil && !row.claimUntil.After(until) {
			a.summary.ExpiredClaims++
		}
	}
	if row.routedAt != nil && !row.routedAt.After(until) && (since.IsZero() || !row.routedAt.Before(since)) {
		latMS := max(int64(0), row.routedAt.Sub(row.createdAt).Milliseconds())
		a.latencies = append(a.latencies, latMS)
	}
	inWindow := includeAllWindow || isActive || inAttentionWindow(row, since, until)
	if inWindow && row.attemptCount > 1 {
		a.summary.ReclaimedItems++
		a.summary.ReclaimsTotal += int64(row.attemptCount - 1)
	}
	if promAllowedAttentionTerminalStatuses[status] && row.completedAt != nil && !row.completedAt.After(until) &&
		(includeAllWindow || !row.completedAt.Before(since)) {
		a.summary.OutcomesTotal++
		a.summary.OutcomesByStatus[status]++
		kind := normalizeAttentionOutcomeKind(row.outcomeKind)
		a.summary.OutcomesByKind[kind]++
	}
}

func (a *attentionAccumulator) finish() AttentionMetricsSummary {
	out := a.summary
	out.RoutingLatency = computeAttentionLatencyStats(a.latencies)
	return out
}

func inAttentionWindow(row attentionRow, since, until time.Time) bool {
	if since.IsZero() {
		return !row.createdAt.After(until)
	}
	if !row.createdAt.Before(since) && !row.createdAt.After(until) {
		return true
	}
	if row.completedAt != nil && !row.completedAt.Before(since) && !row.completedAt.After(until) {
		return true
	}
	if row.routedAt != nil && !row.routedAt.Before(since) && !row.routedAt.After(until) {
		return true
	}
	return false
}

func normalizeAttentionOutcomeKind(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return "unspecified"
	}
	return v
}

func computeAttentionLatencyStats(samples []int64) AttentionLatencyStats {
	n := len(samples)
	if n == 0 {
		return AttentionLatencyStats{}
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	var sum int64
	for _, v := range sorted {
		sum += v
	}
	return AttentionLatencyStats{
		Samples: int64(n),
		AvgMS:   sum / int64(n),
		P50MS:   attentionPercentile(sorted, 0.50),
		P95MS:   attentionPercentile(sorted, 0.95),
	}
}

func attentionPercentile(sorted []int64, q float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(q*float64(len(sorted)))) - 1
	idx = max(0, min(idx, len(sorted)-1))
	return sorted[idx]
}

func queryAttentionRows(ctx context.Context, db dbgen.DBTX, since *time.Time, until time.Time) ([]attentionRow, error) {
	if db == nil {
		return nil, nil
	}
	hasDeskProject, err := dbgen.New(db).OpsHasDeskProjectTable(ctx)
	if err != nil {
		return nil, fmt.Errorf("check desk_project relation: %w", err)
	}
	if !hasDeskProject {
		return nil, nil
	}
	rows, err := db.Query(ctx, attentionMetricsSQL, since, until)
	if err != nil {
		return nil, fmt.Errorf("query task attention metrics: %w", err)
	}
	defer rows.Close()
	var out []attentionRow
	for rows.Next() {
		var r attentionRow
		if err := rows.Scan(
			&r.project, &r.waveID, &r.policy, &r.status,
			&r.attemptCount, &r.claimUntil, &r.createdAt,
			&r.routedAt, &r.completedAt, &r.outcomeKind,
		); err != nil {
			return nil, fmt.Errorf("scan task attention metrics: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read task attention metrics: %w", err)
	}
	return out, nil
}

func loadAttentionMetrics(ctx context.Context, db dbgen.DBTX, since, until time.Time) (*AttentionMetricsReport, error) {
	if db == nil {
		return nil, nil
	}
	rows, err := queryAttentionRows(ctx, db, &since, until)
	if err != nil {
		return nil, err
	}
	return buildAttentionReport(rows, since, until), nil
}

func buildAttentionReport(rows []attentionRow, since, until time.Time) *AttentionMetricsReport {
	total := newAttentionAccumulator()
	byScope := make(map[attentionScopeKey]*attentionAccumulator)
	for _, r := range rows {
		total.add(r, since, until, false)
		key := attentionScopeKey{project: r.project, waveID: r.waveID, policy: r.policy}
		acc := byScope[key]
		if acc == nil {
			acc = newAttentionAccumulator()
			byScope[key] = acc
		}
		acc.add(r, since, until, false)
	}
	scopes := make([]AttentionScopeMetrics, 0, len(byScope))
	for key, acc := range byScope {
		scopes = append(scopes, AttentionScopeMetrics{
			Project:                 key.project,
			WaveID:                  key.waveID,
			Policy:                  key.policy,
			AttentionMetricsSummary: acc.finish(),
		})
	}
	slices.SortFunc(scopes, func(a, b AttentionScopeMetrics) int {
		return cmp.Or(cmp.Compare(a.Project, b.Project), cmp.Compare(a.WaveID, b.WaveID), cmp.Compare(a.Policy, b.Policy))
	})
	return &AttentionMetricsReport{
		AttentionMetricsSummary: total.finish(),
		ByScope:                 scopes,
	}
}

func loadPrometheusAttention(ctx context.Context, db dbgen.DBTX, since7d, now time.Time) (PrometheusAttentionSnapshot, error) {
	if db == nil {
		return PrometheusAttentionSnapshot{}, nil
	}
	rows, err := queryAttentionRows(ctx, db, nil, now)
	if err != nil {
		return PrometheusAttentionSnapshot{}, err
	}
	return buildPrometheusAttention(rows, since7d, now), nil
}

func buildPrometheusAttention(rows []attentionRow, since7d, now time.Time) PrometheusAttentionSnapshot {
	type outcomeKey struct {
		scope       attentionScopeKey
		status      string
		outcomeKind string
	}
	byScope := make(map[attentionScopeKey]*attentionAccumulator)
	outcomes := make(map[outcomeKey]int64)
	for _, r := range rows {
		scope := attentionScopeKey{project: r.project, waveID: r.waveID, policy: r.policy}
		acc := byScope[scope]
		if acc == nil {
			acc = newAttentionAccumulator()
			byScope[scope] = acc
		}
		acc.add(r, since7d, now, true)
		status := strings.ToLower(strings.TrimSpace(r.status))
		if promAllowedAttentionTerminalStatuses[status] && r.completedAt != nil && !r.completedAt.After(now) {
			outcomes[outcomeKey{scope: scope, status: status, outcomeKind: normalizeAttentionOutcomeKind(r.outcomeKind)}]++
		}
	}
	keys := make([]attentionScopeKey, 0, len(byScope))
	for k := range byScope {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b attentionScopeKey) int {
		return cmp.Or(cmp.Compare(a.project, b.project), cmp.Compare(a.waveID, b.waveID), cmp.Compare(a.policy, b.policy))
	})
	var snap PrometheusAttentionSnapshot
	for _, k := range keys {
		sum := byScope[k].finish()
		for _, st := range attentionQueueStatuses {
			if depth := sum.QueueDepthByStatus[st]; depth > 0 {
				snap.QueueDepth = append(snap.QueueDepth, PrometheusAttentionQueueRow{
					Project: k.project, Wave: k.waveID, Policy: k.policy, Status: st, Depth: depth,
				})
			}
		}
		if sum.RoutingLatency.Samples > 0 {
			snap.RoutingLatency = append(snap.RoutingLatency, PrometheusAttentionLatencyRow{
				Project: k.project, Wave: k.waveID, Policy: k.policy,
				AvgMS: sum.RoutingLatency.AvgMS, P50MS: sum.RoutingLatency.P50MS, P95MS: sum.RoutingLatency.P95MS,
			})
		}
		if sum.ReclaimsTotal > 0 {
			snap.Reclaims = append(snap.Reclaims, PrometheusAttentionReclaimRow{
				Project: k.project, Wave: k.waveID, Policy: k.policy, Reclaims: sum.ReclaimsTotal,
			})
		}
	}
	outKeys := make([]outcomeKey, 0, len(outcomes))
	for k := range outcomes {
		outKeys = append(outKeys, k)
	}
	slices.SortFunc(outKeys, func(a, b outcomeKey) int {
		return cmp.Or(
			cmp.Compare(a.scope.project, b.scope.project),
			cmp.Compare(a.scope.waveID, b.scope.waveID),
			cmp.Compare(a.scope.policy, b.scope.policy),
			cmp.Compare(a.status, b.status),
			cmp.Compare(a.outcomeKind, b.outcomeKind),
		)
	})
	for _, k := range outKeys {
		snap.Outcomes = append(snap.Outcomes, PrometheusAttentionOutcomeRow{
			Project: k.scope.project, Wave: k.scope.waveID, Policy: k.scope.policy,
			Status: k.status, OutcomeKind: k.outcomeKind, Total: outcomes[k],
		})
	}
	return snap
}
