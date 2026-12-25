package coordination_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/observability"
)

func TestAttentionStage5LocalAcceptance(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	svc.StopCoordinatorChief()

	// Seed four tasks covering the full Stage 5 local acceptance matrix:
	// 1) live Chief reply (waiting_approval),
	// 2) Chief disabled mid-queue with active worker delivery (waiting_worker),
	// 3) Chief disabled mid-queue without active worker -> deterministic fallback (escalated),
	// 4) expired claim lease reclaimed and closed via fallback (reclaims + escalated).
	chiefTask := f.createApprovedTask(t, "Stage 5 local Chief reply", []string{"pkg/a.go"})
	workerTask := f.createApprovedTask(t, "Stage 5 local worker delivery", []string{"pkg/b.go"})
	fallbackTask := f.createApprovedTask(t, "Stage 5 local fallback escalation", []string{"pkg/c.go"})
	reclaimTask := f.createApprovedTask(t, "Stage 5 local expired lease reclaim", []string{"pkg/d.go"})

	runID := insertAttentionRun(t, f, workerTask, "R1")
	execAttentionSQL(t, f, `
UPDATE coordinator_settings
SET control_level = 'a2', auto_stage = 'review', max_auto_risk = 'standard', chief_enabled = true
WHERE id = 1`)

	draft := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			Output: `{"type":"result","is_error":false,"result":"{\"kind\":\"thread_reply\",\"body\":\"Acknowledged, awaiting operator review.\"}"}`,
		}, nil
	}}
	svc.SetCoordinatorChiefExecutor(draft)

	// Step 1: Route one task with Chief enabled -> waiting_approval.
	chiefSource := sendRoutableAttention(t, f, chiefTask)
	ageAttentionRows(t, f, chiefTask)
	svc.CoordinatorEngine().Start()

	chiefRow := awaitAttentionRows(t, f, chiefTask, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "waiting_approval"
	})[0]
	if chiefRow.ActionCardID == nil || chiefRow.ChiefTurnID == nil ||
		chiefRow.OutcomeKind == nil || *chiefRow.OutcomeKind != "thread_reply" {
		t.Fatalf("unexpected Chief routing row: %+v", chiefRow)
	}
	if got := len(draft.snapshotReqs()); got != 1 {
		t.Fatalf("Chief invocations before disable = %d, want 1", got)
	}

	// Step 2: Disable Chief while the queue is live.
	execAttentionSQL(t, f, "UPDATE coordinator_settings SET chief_enabled = false WHERE id = 1")

	// Enqueue worker delivery, fallback escalation, and an expired claim to reclaim.
	sendRoutableAttention(t, f, workerTask)
	ageAttentionRows(t, f, workerTask)

	sendRoutableAttention(t, f, fallbackTask)
	ageAttentionRows(t, f, fallbackTask)

	sendRoutableAttention(t, f, reclaimTask)
	seedExpiredAttentionClaim(t, f, reclaimTask)

	workerRow := awaitAttentionRows(t, f, workerTask, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "waiting_worker"
	})[0]
	if workerRow.AssignedRunID == nil || *workerRow.AssignedRunID != runID || workerRow.ChiefTurnID != nil {
		t.Fatalf("worker delivery with Chief disabled = %+v, want run %d", workerRow, runID)
	}

	fallbackRow := awaitAttentionRows(t, f, fallbackTask, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "escalated"
	})[0]
	if fallbackRow.ActionCardID == nil || fallbackRow.ChiefTurnID != nil ||
		fallbackRow.OutcomeKind == nil || *fallbackRow.OutcomeKind != "operator_escalation" {
		t.Fatalf("fallback escalation with Chief disabled = %+v", fallbackRow)
	}

	reclaimRow := awaitAttentionRows(t, f, reclaimTask, func(rows []dbgen.TaskAttention) bool {
		return len(rows) == 1 && rows[0].Status == "escalated" && rows[0].AttemptCount == 2
	})[0]
	if reclaimRow.ActionCardID == nil || reclaimRow.ChiefTurnID != nil {
		t.Fatalf("reclaimed row with Chief disabled = %+v", reclaimRow)
	}

	// Disabling Chief must not trigger any hidden model calls for the live queue.
	if got := len(draft.snapshotReqs()); got != 1 {
		t.Fatalf("Chief invocations after disable = %d, want 1 (no hidden calls)", got)
	}

	// Step 3: Verify thread projection and attention_* observability endpoints.
	assertAttentionStage5Projection(t, f, chiefTask, chiefSource)
	assertAttentionStage5Metrics(t, f)
}

func ageAttentionRows(t *testing.T, f *coordTestFixture, task string) {
	t.Helper()
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() - interval '3 seconds' WHERE task_id = $1", task)
}

func seedExpiredAttentionClaim(t *testing.T, f *coordTestFixture, task string) {
	t.Helper()
	execAttentionSQL(t, f, `
UPDATE task_attention
SET status = 'claimed',
    attempt_count = 1,
    claim_token = gen_random_uuid(),
    claim_until = statement_timestamp() - interval '2 seconds',
    created_at = statement_timestamp() - interval '5 seconds'
WHERE task_id = $1`, task)
}

func assertAttentionStage5Projection(t *testing.T, f *coordTestFixture, task string, sourceLetter int64) {
	t.Helper()
	var resp struct {
		Entries []struct {
			SourceLetterID int64  `json:"source_letter_id"`
			Status         string `json:"status"`
		}
		Summary struct {
			Total  int
			Status string
		}
	}
	f.mustOperatorJSON(t, http.MethodGet, "/api/tasks/"+task+"/attention", nil, &resp)
	if resp.Summary.Total != 1 || len(resp.Entries) != 1 ||
		resp.Entries[0].SourceLetterID != sourceLetter || resp.Entries[0].Status != "waiting_approval" {
		t.Fatalf("unexpected task attention projection: %+v", resp)
	}
}

func assertAttentionStage5Metrics(t *testing.T, f *coordTestFixture) {
	t.Helper()
	var opt observability.OptimizationMetricsResponse
	f.mustOperatorJSON(t, http.MethodGet, "/api/metrics/optimization?window=24h", nil, &opt)
	if opt.Attention == nil {
		t.Fatal("expected non-nil Attention section in /api/metrics/optimization")
	}
	att := opt.Attention
	if att.QueueDepthTotal != 2 ||
		att.QueueDepthByStatus["waiting_approval"] != 1 ||
		att.QueueDepthByStatus["waiting_worker"] != 1 {
		t.Fatalf("unexpected queue depth: total=%d by_status=%+v", att.QueueDepthTotal, att.QueueDepthByStatus)
	}
	if att.OutcomesTotal != 2 ||
		att.OutcomesByStatus["escalated"] != 2 ||
		att.OutcomesByKind["operator_escalation"] != 2 {
		t.Fatalf("unexpected outcomes: total=%d by_status=%+v by_kind=%+v",
			att.OutcomesTotal, att.OutcomesByStatus, att.OutcomesByKind)
	}
	if att.ReclaimsTotal < 1 || att.ReclaimedItems < 1 {
		t.Fatalf("expected reclaimed metrics >= 1, got total=%d items=%d", att.ReclaimsTotal, att.ReclaimedItems)
	}
	if att.RoutingLatency.Samples < 3 {
		t.Fatalf("expected routing latency samples >= 3, got %+v", att.RoutingLatency)
	}
	if len(att.ByScope) == 0 || att.ByScope[0].Policy != "a2_review_standard_chief_off" {
		t.Fatalf("unexpected scope breakdown: %+v", att.ByScope)
	}

	rawJSON, err := json.Marshal(opt)
	if err != nil {
		t.Fatal(err)
	}
	rec := f.doOperator(t, http.MethodGet, "/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d %s", rec.Code, rec.Body.String())
	}
	prom := rec.Body.String()

	for _, want := range []string{
		`vernier_attention_queue_depth{`,
		`policy="a2_review_standard_chief_off",status="waiting_approval"} 1`,
		`policy="a2_review_standard_chief_off",status="waiting_worker"} 1`,
		`vernier_attention_routing_latency_seconds{`,
		`vernier_attention_reclaims_total{`,
		`vernier_attention_outcomes_total{`,
		`status="escalated",outcome_kind="operator_escalation"} 2`,
	} {
		if !strings.Contains(prom, want) {
			t.Errorf("Prometheus /metrics missing %q\n%s", want, prom)
		}
	}

	for _, forbidden := range []string{
		"operator_id", "source_actor_id", "decided_by", "presence", "inbox",
		"human_response", "operator:session", "Please review the latest discussion.",
	} {
		if strings.Contains(string(rawJSON), forbidden) {
			t.Errorf("/api/metrics/optimization leaked forbidden token %q", forbidden)
		}
		if strings.Contains(prom, forbidden) {
			t.Errorf("/metrics leaked forbidden token %q", forbidden)
		}
	}
}
