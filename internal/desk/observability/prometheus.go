package observability

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"vernier/internal/desk/dbgen/metricsdb"
)

const (
	maxPromProfileCardinality = 16
	maxPromCodeCardinality    = 16
)

// Prometheus collects the bounded counters and seven-day performance gauges.
func (reports Reports) Prometheus(ctx context.Context, skillSHA string) (PrometheusSnapshot, error) {
	snapshot := PrometheusSnapshot{SkillSHA: ShortSkillSHA(skillSHA)}
	if reports.mq != nil {
		mq := reports.mq
		now := time.Now().UTC()
		since7d := now.Add(-7 * 24 * time.Hour)
		var err error
		if snapshot.Dispatches, err = mq.MetricsPromDispatchesTotal(ctx); err != nil {
			return PrometheusSnapshot{}, err
		}
		if snapshot.Active, err = mq.MetricsPromDispatchesActive(ctx); err != nil {
			return PrometheusSnapshot{}, err
		}
		if snapshot.Tokens, err = mq.MetricsPromTokensTotal(ctx); err != nil {
			return PrometheusSnapshot{}, err
		}
		if snapshot.Friction, err = mq.MetricsPromFrictionTotal(ctx); err != nil {
			return PrometheusSnapshot{}, err
		}
		fpy, err := loadFirstPassYield(ctx, mq, since7d)
		if err != nil {
			return PrometheusSnapshot{}, err
		}
		cycle, err := loadCycleTimeBreakdown(ctx, mq, since7d)
		if err != nil {
			return PrometheusSnapshot{}, err
		}
		if snapshot.Attention, err = loadPrometheusAttention(ctx, reports.db, since7d, now); err != nil {
			return PrometheusSnapshot{}, err
		}
		snapshot.FirstPassYieldPct = fpy.FirstPassYieldPct
		snapshot.QueueMS = cycle.Queue.AvgMS
		snapshot.AgentMS = cycle.Agent.AvgMS
		snapshot.EvalMS = cycle.Eval.AvgMS
		snapshot.HumanMS = cycle.Human.AvgMS
	}
	return snapshot, nil
}

// prometheusAllowedLabels defines the strict low-cardinality label allowlist per metric family.
var prometheusAllowedLabels = map[string]map[string]bool{
	"vernier_dispatches_total":               {"runner_profile": true, "status": true},
	"vernier_dispatches_active":              {"status": true},
	"vernier_tokens_total":                   {"runner_profile": true, "token_type": true},
	"vernier_cost_usd_total":                 {"runner_profile": true},
	"vernier_friction_events_total":          {"kind": true, "code": true},
	"vernier_first_error_events_total":       {"kind": true},
	"vernier_first_pass_yield_ratio":         {},
	"vernier_cycle_time_seconds":             {"phase": true},
	"vernier_telemetry_dropped_events_total":    {},
	"vernier_skill_info":                        {"skill_sha": true},
	"vernier_attention_queue_depth":             {"project": true, "wave": true, "policy": true, "status": true},
	"vernier_attention_routing_latency_seconds": {"project": true, "wave": true, "policy": true, "stat": true},
	"vernier_attention_reclaims_total":          {"project": true, "wave": true, "policy": true},
	"vernier_attention_outcomes_total":          {"project": true, "wave": true, "policy": true, "status": true, "outcome_kind": true},
}

var (
	promAllowedStatuses = map[string]bool{
		"pending_confirm": true, "queued": true, "running": true, "stalled": true,
		"completed": true, "failed": true, "stopped": true, "skipped": true,
	}
	promAllowedKinds = map[string]bool{
		"cli_error": true, "cli_retry": true, "hook_block": true, "hook_allow": true,
		"context_fetch": true, "search_query": true, "eval_run": true,
		"dispatch_failed": true, "path_conflict": true, "skill_use": true,
	}
	promAllowedTokenTypes = map[string]bool{"input": true, "output": true, "cached": true}
	promAllowedPhases     = map[string]bool{"queue": true, "agent": true, "eval": true, "human": true}
)

type promLabel struct {
	key, val string
}

type promSample struct {
	labels []promLabel
	val    string
}

// PrometheusSnapshot contains the rows already selected by the host. Source
// order determines which runner profiles and friction codes retain their labels.
type PrometheusSnapshot struct {
	Dispatches                        []metricsdb.MetricsPromDispatchesTotalRow
	Active                            []metricsdb.MetricsPromDispatchesActiveRow
	Tokens                            []metricsdb.MetricsPromTokensTotalRow
	Friction                          []metricsdb.MetricsPromFrictionTotalRow
	FirstPassYieldPct                 float64
	QueueMS, AgentMS, EvalMS, HumanMS int64
	Dropped                           int64
	SkillSHA                          string
	Attention                         PrometheusAttentionSnapshot
}

// Render encodes the snapshot in Prometheus text format.
func (snapshot PrometheusSnapshot) Render() []byte {
	var buf bytes.Buffer
	writePromDispatches(&buf, snapshot.Dispatches, snapshot.Active)
	writePromTokens(&buf, snapshot.Tokens)
	writePromFriction(&buf, snapshot.Friction)
	writePromFamily(&buf, "vernier_first_pass_yield_ratio", "gauge", "7-day review first-pass yield ratio (0..1).", []promSample{
		{val: formatMetricFloat(snapshot.FirstPassYieldPct / 100.0)},
	})
	writePromFamily(&buf, "vernier_cycle_time_seconds", "gauge", "7-day average cycle time by phase in seconds.", []promSample{
		{labels: []promLabel{{key: "phase", val: normalizePromPhase("queue")}}, val: formatMetricSeconds(snapshot.QueueMS)},
		{labels: []promLabel{{key: "phase", val: normalizePromPhase("agent")}}, val: formatMetricSeconds(snapshot.AgentMS)},
		{labels: []promLabel{{key: "phase", val: normalizePromPhase("eval")}}, val: formatMetricSeconds(snapshot.EvalMS)},
		{labels: []promLabel{{key: "phase", val: normalizePromPhase("human")}}, val: formatMetricSeconds(snapshot.HumanMS)},
	})
	writePromFamily(&buf, "vernier_telemetry_dropped_events_total", "counter", "Total telemetry events dropped by non-blocking ingest queue.", []promSample{
		{val: fmt.Sprintf("%d", snapshot.Dropped)},
	})
	writePromFamily(&buf, "vernier_skill_info", "gauge", "Active embedded skills/vernier digest.", []promSample{
		{labels: []promLabel{{key: "skill_sha", val: normalizePromToken(snapshot.SkillSHA, 12, "unknown")}}, val: "1"},
	})
	writePromAttention(&buf, snapshot.Attention)
	return buf.Bytes()
}

func writePromDispatches(buf *bytes.Buffer, totalRows []metricsdb.MetricsPromDispatchesTotalRow, activeRows []metricsdb.MetricsPromDispatchesActiveRow) {
	type key struct{ profile, status string }
	profileSet := collectBoundedKeys(len(totalRows), maxPromProfileCardinality, func(i int) string {
		return normalizePromToken(totalRows[i].RunnerProfile, 32, "unknown")
	})
	agg := make(map[key]int64, len(totalRows))
	for _, r := range totalRows {
		prof := normalizePromToken(r.RunnerProfile, 32, "unknown")
		if !profileSet[prof] {
			prof = "other"
		}
		k := key{profile: prof, status: normalizePromStatus(r.Status)}
		agg[k] += r.Total
	}
	keys := make([]key, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key) int {
		if c := strings.Compare(a.profile, b.profile); c != 0 {
			return c
		}
		return strings.Compare(a.status, b.status)
	})
	samples := make([]promSample, 0, len(keys))
	for _, k := range keys {
		samples = append(samples, promSample{
			labels: []promLabel{{key: "runner_profile", val: k.profile}, {key: "status", val: k.status}},
			val:    fmt.Sprintf("%d", agg[k]),
		})
	}
	writePromFamily(buf, "vernier_dispatches_total", "counter", "Total coordinator dispatches backed by PostgreSQL.", samples)

	activeByStatus := map[string]int64{"pending_confirm": 0, "queued": 0, "running": 0, "stalled": 0}
	for _, r := range activeRows {
		st := normalizePromStatus(r.Status)
		if _, ok := activeByStatus[st]; ok {
			activeByStatus[st] += r.Active
		}
	}
	activeSamples := make([]promSample, 0, 4)
	for _, st := range []string{"pending_confirm", "queued", "running", "stalled"} {
		activeSamples = append(activeSamples, promSample{
			labels: []promLabel{{key: "status", val: st}},
			val:    fmt.Sprintf("%d", activeByStatus[st]),
		})
	}
	writePromFamily(buf, "vernier_dispatches_active", "gauge", "Active coordinator dispatches by status.", activeSamples)
}

func writePromTokens(buf *bytes.Buffer, rows []metricsdb.MetricsPromTokensTotalRow) {
	profileSet := collectBoundedKeys(len(rows), maxPromProfileCardinality, func(i int) string {
		return normalizePromToken(rows[i].RunnerProfile, 32, "unknown")
	})
	type tokTotals struct {
		in, out, cached int64
		cost            float64
	}
	agg := make(map[string]*tokTotals, len(rows))
	for _, r := range rows {
		prof := normalizePromToken(r.RunnerProfile, 32, "unknown")
		if !profileSet[prof] {
			prof = "other"
		}
		cur := agg[prof]
		if cur == nil {
			cur = &tokTotals{}
			agg[prof] = cur
		}
		cur.in += r.TokensIn
		cur.out += r.TokensOut
		cur.cached += r.CachedTokens
		cur.cost += r.CostUsd
	}
	profiles := make([]string, 0, len(agg))
	for p := range agg {
		profiles = append(profiles, p)
	}
	slices.Sort(profiles)

	tokSamples := make([]promSample, 0, len(profiles)*3)
	costSamples := make([]promSample, 0, len(profiles))
	for _, prof := range profiles {
		cur := agg[prof]
		for _, pair := range []struct {
			kind string
			val  int64
		}{{"input", cur.in}, {"output", cur.out}, {"cached", cur.cached}} {
			if !promAllowedTokenTypes[pair.kind] {
				continue
			}
			tokSamples = append(tokSamples, promSample{
				labels: []promLabel{{key: "runner_profile", val: prof}, {key: "token_type", val: pair.kind}},
				val:    fmt.Sprintf("%d", pair.val),
			})
		}
		costSamples = append(costSamples, promSample{
			labels: []promLabel{{key: "runner_profile", val: prof}},
			val:    formatMetricFloat(RoundUSD(cur.cost)),
		})
	}
	writePromFamily(buf, "vernier_tokens_total", "counter", "Total LLM tokens recorded in PostgreSQL run_telemetry.", tokSamples)
	writePromFamily(buf, "vernier_cost_usd_total", "counter", "Total LLM spend in USD recorded in PostgreSQL run_telemetry.", costSamples)
}

func writePromFriction(buf *bytes.Buffer, rows []metricsdb.MetricsPromFrictionTotalRow) {
	// Rows arrive sorted by total DESC; keep top maxPromCodeCardinality codes and fold tail into "other".
	allowedCodes := collectBoundedKeys(len(rows), maxPromCodeCardinality, func(i int) string {
		return normalizePromToken(rows[i].Code, 32, "none")
	})
	type frKey struct{ kind, code string }
	agg := make(map[frKey]int64, len(rows))
	firstErrByKind := make(map[string]int64)
	for _, r := range rows {
		kind := normalizePromKind(r.Kind)
		code := normalizePromToken(r.Code, 32, "none")
		if !allowedCodes[code] {
			code = "other"
		}
		agg[frKey{kind: kind, code: code}] += r.Total
		firstErrByKind[kind] += r.FirstErrors
	}
	keys := make([]frKey, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b frKey) int {
		if c := strings.Compare(a.kind, b.kind); c != 0 {
			return c
		}
		return strings.Compare(a.code, b.code)
	})
	frSamples := make([]promSample, 0, len(keys))
	for _, k := range keys {
		frSamples = append(frSamples, promSample{
			labels: []promLabel{{key: "kind", val: k.kind}, {key: "code", val: k.code}},
			val:    fmt.Sprintf("%d", agg[k]),
		})
	}
	writePromFamily(buf, "vernier_friction_events_total", "counter", "Total harness friction and CLI/hook telemetry events.", frSamples)

	kinds := make([]string, 0, len(firstErrByKind))
	for k := range firstErrByKind {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	feSamples := make([]promSample, 0, len(kinds))
	for _, k := range kinds {
		feSamples = append(feSamples, promSample{
			labels: []promLabel{{key: "kind", val: k}},
			val:    fmt.Sprintf("%d", firstErrByKind[k]),
		})
	}
	writePromFamily(buf, "vernier_first_error_events_total", "counter", "Total root-cause (is_first_error=true) harness events.", feSamples)
}

func writePromFamily(buf *bytes.Buffer, name, metricType, help string, samples []promSample) {
	allowed := prometheusAllowedLabels[name]
	fmt.Fprintf(buf, "# HELP %s %s\n", name, help)
	fmt.Fprintf(buf, "# TYPE %s %s\n", name, metricType)
	for _, s := range samples {
		if len(s.labels) == 0 {
			fmt.Fprintf(buf, "%s %s\n", name, s.val)
			continue
		}
		buf.WriteString(name)
		buf.WriteByte('{')
		written := 0
		for _, lbl := range s.labels {
			if !allowed[lbl.key] {
				continue
			}
			if written > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(lbl.key)
			buf.WriteString(`="`)
			buf.WriteString(escapePromLabelValue(lbl.val))
			buf.WriteByte('"')
			written++
		}
		buf.WriteString("} ")
		buf.WriteString(s.val)
		buf.WriteByte('\n')
	}
}

func collectBoundedKeys(n, limit int, fn func(int) string) map[string]bool {
	set := make(map[string]bool, min(n, limit))
	for i := 0; i < n && len(set) < limit; i++ {
		set[fn(i)] = true
	}
	return set
}

func normalizePromStatus(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	if promAllowedStatuses[v] {
		return v
	}
	return "other"
}

func normalizePromKind(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	if promAllowedKinds[v] {
		return v
	}
	return "other"
}

func normalizePromPhase(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	if promAllowedPhases[v] {
		return v
	}
	return "other"
}

func normalizePromToken(s string, maxLen int, fallback string) string {
	raw := strings.ToLower(strings.TrimSpace(s))
	if raw == "" {
		return fallback
	}
	var b strings.Builder
	b.Grow(min(len(raw), maxLen))
	for _, r := range raw {
		if b.Len() >= maxLen {
			break
		}
		isValid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.'
		if isValid {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return fallback
	}
	return out
}

func escapePromLabelValue(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
	return r.Replace(s)
}

// RoundUSD gives the same six-decimal precision to telemetry and exported costs.
func RoundUSD(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func formatMetricFloat(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatMetricSeconds(ms int64) string {
	if ms <= 0 {
		return "0"
	}
	return fmt.Sprintf("%.6f", float64(ms)/1000.0)
}

type promAttentionScope struct{ project, wave, policy string }

type promAttentionBounds struct{ projects, waves, policies map[string]bool }

func collectAttentionBounds(n int, at func(int) (string, string, string)) promAttentionBounds {
	return promAttentionBounds{
		projects: collectBoundedKeys(n, maxPromAttentionProjectCardinality, func(i int) string {
			p, _, _ := at(i)
			return normalizePromToken(p, 32, "unknown")
		}),
		waves: collectBoundedKeys(n, maxPromAttentionWaveCardinality, func(i int) string {
			_, w, _ := at(i)
			return normalizePromToken(w, 36, "none")
		}),
		policies: collectBoundedKeys(n, maxPromAttentionPolicyCardinality, func(i int) string {
			_, _, pol := at(i)
			return normalizePromToken(pol, 32, "default")
		}),
	}
}

func (b promAttentionBounds) scope(project, wave, policy string) promAttentionScope {
	return promAttentionScope{
		project: boundPromValue(normalizePromToken(project, 32, "unknown"), b.projects),
		wave:    boundPromValue(normalizePromToken(wave, 36, "none"), b.waves),
		policy:  boundPromValue(normalizePromToken(policy, 32, "default"), b.policies),
	}
}

func (s promAttentionScope) compare(other promAttentionScope) int {
	return cmp.Or(cmp.Compare(s.project, other.project), cmp.Compare(s.wave, other.wave), cmp.Compare(s.policy, other.policy))
}

func (s promAttentionScope) labels(extra ...promLabel) []promLabel {
	out := make([]promLabel, 0, 3+len(extra))
	out = append(out, promLabel{key: "project", val: s.project}, promLabel{key: "wave", val: s.wave}, promLabel{key: "policy", val: s.policy})
	return append(out, extra...)
}

func writePromAttention(buf *bytes.Buffer, snap PrometheusAttentionSnapshot) {
	writePromAttentionQueueDepth(buf, snap.QueueDepth)
	writePromAttentionLatency(buf, snap.RoutingLatency)
	writePromAttentionReclaims(buf, snap.Reclaims)
	writePromAttentionOutcomes(buf, snap.Outcomes)
}

func writePromAttentionQueueDepth(buf *bytes.Buffer, rows []PrometheusAttentionQueueRow) {
	bounds := collectAttentionBounds(len(rows), func(i int) (string, string, string) {
		return rows[i].Project, rows[i].Wave, rows[i].Policy
	})
	type qKey struct {
		scope  promAttentionScope
		status string
	}
	agg := make(map[qKey]int64, len(rows))
	for _, r := range rows {
		agg[qKey{scope: bounds.scope(r.Project, r.Wave, r.Policy), status: normalizePromAttentionStatus(r.Status, promAllowedAttentionQueueStatuses)}] += r.Depth
	}
	keys := make([]qKey, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b qKey) int { return cmp.Or(a.scope.compare(b.scope), cmp.Compare(a.status, b.status)) })
	samples := make([]promSample, 0, len(keys))
	for _, k := range keys {
		samples = append(samples, promSample{labels: k.scope.labels(promLabel{key: "status", val: k.status}), val: fmt.Sprintf("%d", agg[k])})
	}
	writePromFamily(buf, "vernier_attention_queue_depth", "gauge", "Current Task Attention queue depth by project, wave, policy, and status.", samples)
}

func writePromAttentionLatency(buf *bytes.Buffer, rows []PrometheusAttentionLatencyRow) {
	bounds := collectAttentionBounds(len(rows), func(i int) (string, string, string) {
		return rows[i].Project, rows[i].Wave, rows[i].Policy
	})
	type lKey struct {
		scope promAttentionScope
		stat  string
	}
	type lAcc struct{ sumMS, count int64 }
	agg := make(map[lKey]*lAcc, len(rows)*3)
	addStat := func(scope promAttentionScope, stat string, ms int64) {
		cur := agg[lKey{scope: scope, stat: stat}]
		if cur == nil {
			cur = &lAcc{}
			agg[lKey{scope: scope, stat: stat}] = cur
		}
		cur.sumMS += max(int64(0), ms)
		cur.count++
	}
	for _, r := range rows {
		sc := bounds.scope(r.Project, r.Wave, r.Policy)
		addStat(sc, "avg", r.AvgMS)
		addStat(sc, "p50", r.P50MS)
		addStat(sc, "p95", r.P95MS)
	}
	keys := make([]lKey, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b lKey) int { return cmp.Or(a.scope.compare(b.scope), cmp.Compare(a.stat, b.stat)) })
	samples := make([]promSample, 0, len(keys))
	for _, k := range keys {
		cur := agg[k]
		valMS := int64(0)
		if cur.count > 0 {
			valMS = cur.sumMS / cur.count
		}
		samples = append(samples, promSample{
			labels: k.scope.labels(promLabel{key: "stat", val: normalizePromAttentionStatus(k.stat, promAllowedAttentionStats)}),
			val:    formatMetricSeconds(valMS),
		})
	}
	writePromFamily(buf, "vernier_attention_routing_latency_seconds", "gauge", "7-day Task Attention machine routing latency in seconds by project, wave, policy, and stat.", samples)
}

func writePromAttentionReclaims(buf *bytes.Buffer, rows []PrometheusAttentionReclaimRow) {
	bounds := collectAttentionBounds(len(rows), func(i int) (string, string, string) {
		return rows[i].Project, rows[i].Wave, rows[i].Policy
	})
	agg := make(map[promAttentionScope]int64, len(rows))
	for _, r := range rows {
		agg[bounds.scope(r.Project, r.Wave, r.Policy)] += r.Reclaims
	}
	keys := make([]promAttentionScope, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b promAttentionScope) int { return a.compare(b) })
	samples := make([]promSample, 0, len(keys))
	for _, k := range keys {
		samples = append(samples, promSample{labels: k.labels(), val: fmt.Sprintf("%d", agg[k])})
	}
	writePromFamily(buf, "vernier_attention_reclaims_total", "counter", "Total Task Attention repeated claim attempts by project, wave, and policy.", samples)
}

func writePromAttentionOutcomes(buf *bytes.Buffer, rows []PrometheusAttentionOutcomeRow) {
	bounds := collectAttentionBounds(len(rows), func(i int) (string, string, string) {
		return rows[i].Project, rows[i].Wave, rows[i].Policy
	})
	kinds := collectBoundedKeys(len(rows), maxPromAttentionOutcomeCardinality, func(i int) string {
		return normalizePromToken(rows[i].OutcomeKind, 32, "unspecified")
	})
	type oKey struct {
		scope        promAttentionScope
		status, kind string
	}
	agg := make(map[oKey]int64, len(rows))
	for _, r := range rows {
		k := oKey{
			scope:  bounds.scope(r.Project, r.Wave, r.Policy),
			status: normalizePromAttentionStatus(r.Status, promAllowedAttentionTerminalStatuses),
			kind:   boundPromValue(normalizePromToken(r.OutcomeKind, 32, "unspecified"), kinds),
		}
		agg[k] += r.Total
	}
	keys := make([]oKey, 0, len(agg))
	for k := range agg {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b oKey) int {
		return cmp.Or(a.scope.compare(b.scope), cmp.Compare(a.status, b.status), cmp.Compare(a.kind, b.kind))
	})
	samples := make([]promSample, 0, len(keys))
	for _, k := range keys {
		samples = append(samples, promSample{
			labels: k.scope.labels(promLabel{key: "status", val: k.status}, promLabel{key: "outcome_kind", val: k.kind}),
			val:    fmt.Sprintf("%d", agg[k]),
		})
	}
	writePromFamily(buf, "vernier_attention_outcomes_total", "counter", "Total terminal Task Attention outcomes by project, wave, policy, status, and outcome kind.", samples)
}

func boundPromValue(val string, allowed map[string]bool) string {
	if allowed[val] {
		return val
	}
	return "other"
}

func normalizePromAttentionStatus(s string, allowed map[string]bool) string {
	v := strings.ToLower(strings.TrimSpace(s))
	if allowed[v] {
		return v
	}
	return "other"
}
