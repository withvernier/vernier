package observability

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen/metricsdb"
)

func TestPrometheusUnitsAndOrder(t *testing.T) {
	snapshot := PrometheusSnapshot{
		Dispatches: []metricsdb.MetricsPromDispatchesTotalRow{
			{RunnerProfile: "Zed", Status: "unknown", Total: 5},
			{RunnerProfile: "Alpha", Status: "completed", Total: 2},
			{RunnerProfile: "alpha", Status: "COMPLETED", Total: 7},
		},
		Active: []metricsdb.MetricsPromDispatchesActiveRow{{Status: "queued", Active: 2}},
		Tokens: []metricsdb.MetricsPromTokensTotalRow{
			{RunnerProfile: "Alpha", TokensIn: 3, TokensOut: 7, CachedTokens: 9, CostUsd: 0.0000004},
			{RunnerProfile: " alpha ", TokensIn: 8, TokensOut: 5, CachedTokens: 10, CostUsd: 0.0000004},
		},
		FirstPassYieldPct: 67.5,
		QueueMS:           1500, AgentMS: 30, EvalMS: -25, HumanMS: 1,
		Dropped: 4, SkillSHA: "1234567890ABCDEF",
	}
	text := string(snapshot.Render())
	expected := []string{
		`vernier_dispatches_total{runner_profile="alpha",status="completed"} 9`,
		`vernier_dispatches_total{runner_profile="zed",status="other"} 5`,
		`vernier_dispatches_active{status="queued"} 2`,
		`vernier_tokens_total{runner_profile="alpha",token_type="input"} 11`,
		`vernier_tokens_total{runner_profile="alpha",token_type="output"} 12`,
		`vernier_tokens_total{runner_profile="alpha",token_type="cached"} 19`,
		`vernier_cost_usd_total{runner_profile="alpha"} 0.000001`,
		`vernier_first_pass_yield_ratio 0.675`,
		`vernier_cycle_time_seconds{phase="queue"} 1.500000`,
		`vernier_cycle_time_seconds{phase="agent"} 0.030000`,
		`vernier_cycle_time_seconds{phase="eval"} 0`,
		`vernier_cycle_time_seconds{phase="human"} 0.001000`,
		`vernier_telemetry_dropped_events_total 4`,
		`vernier_skill_info{skill_sha="1234567890ab"} 1`,
	}
	for _, line := range expected {
		if strings.Count(text, line+"\n") != 1 {
			t.Errorf("expected exactly one %q in\n%s", line, text)
		}
	}
	snapshot.Dispatches[0], snapshot.Dispatches[2] = snapshot.Dispatches[2], snapshot.Dispatches[0]
	if string(snapshot.Render()) != text {
		t.Fatal("row order affected exposition within the cardinality limit")
	}
}

func TestPrometheusOverflowFoldsTotals(t *testing.T) {
	var snapshot PrometheusSnapshot
	for i := 1; i <= 19; i++ {
		key := fmt.Sprintf("label_%02d", i)
		snapshot.Dispatches = append(snapshot.Dispatches, metricsdb.MetricsPromDispatchesTotalRow{RunnerProfile: key, Status: "running", Total: 2})
		snapshot.Tokens = append(snapshot.Tokens, metricsdb.MetricsPromTokensTotalRow{RunnerProfile: key, TokensIn: 3})
		snapshot.Friction = append(snapshot.Friction, metricsdb.MetricsPromFrictionTotalRow{Kind: "hook_block", Code: key, Total: 4, FirstErrors: 1})
	}
	text := string(snapshot.Render())
	for _, line := range []string{
		`vernier_dispatches_total{runner_profile="other",status="running"} 6`,
		`vernier_tokens_total{runner_profile="other",token_type="input"} 9`,
		`vernier_friction_events_total{kind="hook_block",code="other"} 12`,
		`vernier_first_error_events_total{kind="hook_block"} 19`,
	} {
		if strings.Count(text, line+"\n") != 1 {
			t.Errorf("missing folded sum %q", line)
		}
	}
	if strings.Contains(text, "label_17") || !strings.Contains(text, "label_16") {
		t.Fatal("incorrect label boundary")
	}
}

func TestPrometheusLabelsAndUnavailableNumbers(t *testing.T) {
	var buf bytes.Buffer
	writePromFamily(&buf, "vernier_dispatches_active", "gauge", "active", []promSample{{
		labels: []promLabel{{key: "task_id", val: "private"}, {key: "status", val: "a\\b\n\"c"}},
		val:    "1",
	}})
	if strings.Contains(buf.String(), "private") || !strings.Contains(buf.String(), `vernier_dispatches_active{status="a\\b\n\"c"} 1`) {
		t.Fatalf("label allowlist or escaping failed: %q", buf.String())
	}
	snapshot := PrometheusSnapshot{FirstPassYieldPct: math.NaN(), Tokens: []metricsdb.MetricsPromTokensTotalRow{{CostUsd: math.Inf(1)}}}
	text := string(snapshot.Render())
	for _, line := range []string{`vernier_first_pass_yield_ratio 0`, `vernier_cost_usd_total{runner_profile="unknown"} 0`, `vernier_skill_info{skill_sha="unknown"} 1`} {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("missing fallback %q", line)
		}
	}
}

func TestPrometheusAttentionExpositionAndAllowlist(t *testing.T) {
	snapshot := PrometheusSnapshot{
		Attention: PrometheusAttentionSnapshot{
			QueueDepth: []PrometheusAttentionQueueRow{
				{Project: "Proj-A", Wave: "wave-1", Policy: "a2_review_standard_chief_on", Status: "PENDING", Depth: 2},
				{Project: "proj-a", Wave: "wave-1", Policy: "a2_review_standard_chief_on", Status: "pending", Depth: 1},
				{Project: "proj-a", Wave: "", Policy: "", Status: "unexpected", Depth: 4},
			},
			RoutingLatency: []PrometheusAttentionLatencyRow{
				{Project: "proj-a", Wave: "wave-1", Policy: "a2_review_standard_chief_on", AvgMS: 1500, P50MS: 1000, P95MS: 2500},
			},
			Reclaims: []PrometheusAttentionReclaimRow{
				{Project: "proj-a", Wave: "wave-1", Policy: "a2_review_standard_chief_on", Reclaims: 5},
			},
			Outcomes: []PrometheusAttentionOutcomeRow{
				{Project: "proj-a", Wave: "wave-1", Policy: "a2_review_standard_chief_on", Status: "COMPLETED", OutcomeKind: "answered", Total: 3},
				{Project: "proj-a", Wave: "wave-1", Policy: "a2_review_standard_chief_on", Status: "unknown", OutcomeKind: "", Total: 1},
			},
		},
	}
	text := string(snapshot.Render())
	expected := []string{
		`vernier_attention_queue_depth{project="proj-a",wave="wave-1",policy="a2_review_standard_chief_on",status="pending"} 3`,
		`vernier_attention_queue_depth{project="proj-a",wave="none",policy="default",status="other"} 4`,
		`vernier_attention_routing_latency_seconds{project="proj-a",wave="wave-1",policy="a2_review_standard_chief_on",stat="avg"} 1.500000`,
		`vernier_attention_routing_latency_seconds{project="proj-a",wave="wave-1",policy="a2_review_standard_chief_on",stat="p50"} 1.000000`,
		`vernier_attention_routing_latency_seconds{project="proj-a",wave="wave-1",policy="a2_review_standard_chief_on",stat="p95"} 2.500000`,
		`vernier_attention_reclaims_total{project="proj-a",wave="wave-1",policy="a2_review_standard_chief_on"} 5`,
		`vernier_attention_outcomes_total{project="proj-a",wave="wave-1",policy="a2_review_standard_chief_on",status="completed",outcome_kind="answered"} 3`,
		`vernier_attention_outcomes_total{project="proj-a",wave="wave-1",policy="a2_review_standard_chief_on",status="other",outcome_kind="unspecified"} 1`,
	}
	for _, line := range expected {
		if strings.Count(text, line+"\n") != 1 {
			t.Errorf("expected exactly one %q in\n%s", line, text)
		}
	}

	// Verify strict label allowlist drops human/private labels on every vernier_attention_* family.
	forbiddenLabels := []string{"operator_id", "source_actor_id", "presence", "inbox_activity", "human_response_ms", "task_id"}
	attentionFamilies := []string{
		"vernier_attention_queue_depth",
		"vernier_attention_routing_latency_seconds",
		"vernier_attention_reclaims_total",
		"vernier_attention_outcomes_total",
	}
	for _, family := range attentionFamilies {
		allowed := prometheusAllowedLabels[family]
		if len(allowed) == 0 {
			t.Fatalf("missing allowlist for %s", family)
		}
		var buf bytes.Buffer
		labels := []promLabel{{key: "project", val: "proj-a"}}
		for _, bad := range forbiddenLabels {
			if allowed[bad] {
				t.Errorf("allowlist for %s must not permit %q", family, bad)
			}
			labels = append(labels, promLabel{key: bad, val: "secret-val"})
		}
		writePromFamily(&buf, family, "gauge", "help", []promSample{{labels: labels, val: "1"}})
		if strings.Contains(buf.String(), "secret-val") {
			t.Errorf("%s leaked disallowed label: %s", family, buf.String())
		}
	}

	// Verify cardinality overflow folds into "other".
	var overflow PrometheusSnapshot
	for i := 1; i <= 19; i++ {
		p := fmt.Sprintf("proj_%02d", i)
		overflow.Attention.QueueDepth = append(overflow.Attention.QueueDepth, PrometheusAttentionQueueRow{
			Project: p, Wave: "w1", Policy: "p1", Status: "pending", Depth: 2,
		})
		overflow.Attention.Reclaims = append(overflow.Attention.Reclaims, PrometheusAttentionReclaimRow{
			Project: p, Wave: "w1", Policy: "p1", Reclaims: 3,
		})
	}
	ovText := string(overflow.Render())
	for _, line := range []string{
		`vernier_attention_queue_depth{project="other",wave="w1",policy="p1",status="pending"} 6`,
		`vernier_attention_reclaims_total{project="other",wave="w1",policy="p1"} 9`,
	} {
		if strings.Count(ovText, line+"\n") != 1 {
			t.Errorf("missing folded attention overflow %q in\n%s", line, ovText)
		}
	}
	if strings.Contains(ovText, "proj_17") || !strings.Contains(ovText, "proj_16") {
		t.Fatal("incorrect attention project cardinality boundary")
	}
}
