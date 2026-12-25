package observability

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/desktest"
)

func TestAttentionMetricsAggregationAndScopes(t *testing.T) {
	now := time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)

	ptr := func(ts time.Time) *time.Time { return &ts }
	rows := []attentionRow{
		{
			project: "proj-a", waveID: "wave-1", policy: "a2_review_standard_chief_on",
			status: "pending", attemptCount: 0, createdAt: now.Add(-15 * time.Second),
		},
		{
			project: "proj-a", waveID: "wave-1", policy: "a2_review_standard_chief_on",
			status: "claimed", attemptCount: 2, createdAt: now.Add(-30 * time.Second),
			claimUntil: ptr(now.Add(-5 * time.Second)),
		},
		{
			project: "proj-a", waveID: "wave-1", policy: "a2_review_standard_chief_on",
			status: "waiting_approval", attemptCount: 1, createdAt: now.Add(-20 * time.Second),
			routedAt: ptr(now.Add(-17 * time.Second)), // 3000ms machine routing latency
		},
		{
			project: "proj-a", waveID: "wave-1", policy: "a2_review_standard_chief_on",
			status: "completed", attemptCount: 3, createdAt: now.Add(-60 * time.Second),
			routedAt: ptr(now.Add(-59 * time.Second)), completedAt: ptr(now.Add(-59 * time.Second)), // 1000ms
			outcomeKind: "answered",
		},
		{
			project: "proj-b", waveID: "", policy: "a0_manual_low_chief_off",
			status: "escalated", attemptCount: 2, createdAt: now.Add(-40 * time.Second),
			routedAt: ptr(now.Add(-35 * time.Second)), completedAt: ptr(now.Add(-35 * time.Second)), // 5000ms
			outcomeKind: "operator_escalation",
		},
		{
			project: "proj-b", waveID: "", policy: "a0_manual_low_chief_off",
			status: "superseded", attemptCount: 1, createdAt: now.Add(-50 * time.Second),
			routedAt: ptr(now.Add(-52 * time.Second)), completedAt: ptr(now.Add(-48 * time.Second)), // negative skew -> clamped to 0
			outcomeKind: "",
		},
	}

	report := buildAttentionReport(rows, since, now)
	if report.QueueDepthTotal != 3 {
		t.Fatalf("QueueDepthTotal = %d, want 3", report.QueueDepthTotal)
	}
	if report.QueueDepthByStatus["pending"] != 1 || report.QueueDepthByStatus["claimed"] != 1 ||
		report.QueueDepthByStatus["waiting_approval"] != 1 || report.QueueDepthByStatus["deferred"] != 0 {
		t.Fatalf("QueueDepthByStatus = %+v", report.QueueDepthByStatus)
	}
	if report.OldestQueuedAgeMS != 30000 {
		t.Fatalf("OldestQueuedAgeMS = %d, want 30000", report.OldestQueuedAgeMS)
	}
	if report.ExpiredClaims != 1 {
		t.Fatalf("ExpiredClaims = %d, want 1", report.ExpiredClaims)
	}
	// Latencies: [0, 1000, 3000, 5000] -> avg 2250, p50 1000, p95 5000.
	wantLatency := AttentionLatencyStats{Samples: 4, AvgMS: 2250, P50MS: 1000, P95MS: 5000}
	if report.RoutingLatency != wantLatency {
		t.Fatalf("RoutingLatency = %+v, want %+v", report.RoutingLatency, wantLatency)
	}
	if report.ReclaimedItems != 3 || report.ReclaimsTotal != 4 {
		t.Fatalf("reclaims = (%d items, %d total), want (3, 4)", report.ReclaimedItems, report.ReclaimsTotal)
	}
	if report.OutcomesTotal != 3 || report.OutcomesByStatus["completed"] != 1 ||
		report.OutcomesByStatus["escalated"] != 1 || report.OutcomesByStatus["superseded"] != 1 {
		t.Fatalf("outcomes = %d %+v", report.OutcomesTotal, report.OutcomesByStatus)
	}
	if report.OutcomesByKind["answered"] != 1 || report.OutcomesByKind["operator_escalation"] != 1 ||
		report.OutcomesByKind["unspecified"] != 1 {
		t.Fatalf("OutcomesByKind = %+v", report.OutcomesByKind)
	}
	if len(report.ByScope) != 2 || report.ByScope[0].Project != "proj-a" || report.ByScope[1].Project != "proj-b" {
		t.Fatalf("ByScope order/len = %+v", report.ByScope)
	}
	if report.ByScope[0].WaveID != "wave-1" || report.ByScope[0].Policy != "a2_review_standard_chief_on" ||
		report.ByScope[0].QueueDepthTotal != 3 || report.ByScope[0].ReclaimsTotal != 3 {
		t.Fatalf("ByScope[0] = %+v", report.ByScope[0])
	}
}

func TestAttentionMetricsExcludesHumanPrivacyFields(t *testing.T) {
	forbiddenSQL := []string{
		"source_actor_id", "operator_id", "decided_by", "decided_at",
		"granted_by_actor", "author_principal_id", "ingress_principal_id",
		"presence", "inbox", "human_response",
	}
	lowerSQL := strings.ToLower(loadListAttentionMetricsSQL(t))
	for _, token := range forbiddenSQL {
		if strings.Contains(lowerSQL, token) {
			t.Errorf("ListAttentionMetrics SQL must not reference forbidden human field %q", token)
		}
	}

	forbiddenStruct := []string{
		"operator", "actor", "presence", "inbox", "human",
		"decided_by", "decided_at", "principal", "source_actor",
	}
	typesToAudit := []reflect.Type{
		reflect.TypeOf(AttentionMetricsReport{}),
		reflect.TypeOf(AttentionMetricsSummary{}),
		reflect.TypeOf(AttentionScopeMetrics{}),
		reflect.TypeOf(AttentionLatencyStats{}),
		reflect.TypeOf(PrometheusAttentionSnapshot{}),
		reflect.TypeOf(PrometheusAttentionQueueRow{}),
		reflect.TypeOf(PrometheusAttentionLatencyRow{}),
		reflect.TypeOf(PrometheusAttentionReclaimRow{}),
		reflect.TypeOf(PrometheusAttentionOutcomeRow{}),
	}
	for _, typ := range typesToAudit {
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			check := strings.ToLower(f.Name + " " + f.Tag.Get("json"))
			for _, bad := range forbiddenStruct {
				if strings.Contains(check, bad) {
					t.Errorf("type %s field %s (%q) contains forbidden privacy token %q", typ.Name(), f.Name, f.Tag.Get("json"), bad)
				}
			}
		}
	}

	raw, err := json.Marshal(OptimizationMetricsResponse{
		Attention: buildAttentionReport(nil, time.Time{}, time.Now().UTC()),
	})
	if err != nil {
		t.Fatal(err)
	}
	lowerJSON := strings.ToLower(string(raw))
	for _, token := range forbiddenSQL {
		if strings.Contains(lowerJSON, token) {
			t.Errorf("OptimizationMetricsResponse JSON contains forbidden token %q: %s", token, lowerJSON)
		}
	}
	for _, required := range []string{
		`"attention_queue_depth"`, `"attention_queue_depth_by_status"`,
		`"attention_routing_latency"`, `"attention_reclaims_total"`,
		`"attention_outcomes_total"`, `"by_scope"`,
	} {
		if !strings.Contains(string(raw), required) {
			t.Errorf("OptimizationMetricsResponse JSON missing %s: %s", required, string(raw))
		}
	}
}

func TestAttentionMetricsOptimizationAndPrometheusPG17(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()

	now := time.Now().UTC().Truncate(time.Second)
	since := now.Add(-24 * time.Hour)
	const waveID = "7f15d25c-8e2c-4c94-8d0b-a7671e121cb9"
	seedAttentionMetricsFixture(t, ctx, pool, now, waveID)

	reports := NewReports(pool, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`{"tasks":[]}`), nil
	}, L4Codes{})

	opt, err := reports.Optimization(ctx, "24h", since, now, "current")
	if err != nil {
		t.Fatal(err)
	}
	if opt.Attention == nil {
		t.Fatal("expected non-nil Attention report in OptimizationMetricsResponse")
	}
	att := opt.Attention
	if att.QueueDepthTotal != 3 || att.ExpiredClaims != 1 || att.ReclaimsTotal != 3 || att.ReclaimedItems != 2 || att.OutcomesTotal != 1 {
		t.Fatalf("unexpected attention summary: %+v", att.AttentionMetricsSummary)
	}
	// Routing latency samples: 1000ms (completed) and 3000ms (card created_at, NOT decided_at +1h).
	if att.RoutingLatency.Samples != 2 || att.RoutingLatency.AvgMS != 2000 || att.RoutingLatency.P50MS != 1000 || att.RoutingLatency.P95MS != 3000 {
		t.Fatalf("RoutingLatency = %+v, want samples=2 avg=2000 p50=1000 p95=3000", att.RoutingLatency)
	}
	if len(att.ByScope) != 1 || att.ByScope[0].Project != "proj-alpha" || att.ByScope[0].WaveID != waveID ||
		att.ByScope[0].Policy != "a2_review_standard_chief_on" {
		t.Fatalf("ByScope = %+v", att.ByScope)
	}

	rawJSON, err := json.Marshal(opt)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := reports.Prometheus(ctx, "abcdef123456")
	if err != nil {
		t.Fatal(err)
	}
	promText := string(snap.Render())

	for _, secret := range []string{"secret-alice", "secret-bob", "operator_id", "source_actor_id", "decided_by", "presence", "inbox"} {
		if strings.Contains(string(rawJSON), secret) {
			t.Errorf("OptimizationMetricsResponse JSON leaked forbidden data %q", secret)
		}
		if strings.Contains(promText, secret) {
			t.Errorf("Prometheus exposition leaked forbidden data %q", secret)
		}
	}
	wantPolicy := "a2_review_standard_chief_on"
	for _, line := range []string{
		`vernier_attention_queue_depth{project="proj-alpha",wave="` + waveID + `",policy="` + wantPolicy + `",status="pending"} 1`,
		`vernier_attention_queue_depth{project="proj-alpha",wave="` + waveID + `",policy="` + wantPolicy + `",status="claimed"} 1`,
		`vernier_attention_queue_depth{project="proj-alpha",wave="` + waveID + `",policy="` + wantPolicy + `",status="waiting_approval"} 1`,
		`vernier_attention_routing_latency_seconds{project="proj-alpha",wave="` + waveID + `",policy="` + wantPolicy + `",stat="avg"} 2.000000`,
		`vernier_attention_reclaims_total{project="proj-alpha",wave="` + waveID + `",policy="` + wantPolicy + `"} 3`,
		`vernier_attention_outcomes_total{project="proj-alpha",wave="` + waveID + `",policy="` + wantPolicy + `",status="completed",outcome_kind="answered"} 1`,
	} {
		if !strings.Contains(promText, line+"\n") {
			t.Errorf("Prometheus output missing %q\n%s", line, promText)
		}
	}
}

func loadListAttentionMetricsSQL(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "sql", "queries", "observability_ops.sql"))
	if err != nil {
		t.Fatalf("read observability_ops.sql: %v", err)
	}
	const marker = "-- name: ListAttentionMetrics :many"
	_, after, ok := strings.Cut(string(raw), marker)
	if !ok {
		t.Fatalf("observability_ops.sql missing %q", marker)
	}
	if nextIdx := strings.Index(after, "\n-- name:"); nextIdx >= 0 {
		after = after[:nextIdx]
	}
	query := strings.TrimSpace(after)
	if query == "" {
		t.Fatalf("ListAttentionMetrics query body is empty")
	}
	return query
}

func seedAttentionMetricsFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, now time.Time, waveID string) {
	t.Helper()
	const taskID = "6b5a52db-50e4-43c4-9ad2-3d217f8d65f1"
	for _, migration := range []string{"013_create_desk_project.sql", "014_alter_desk_project_ids.sql"} {
		desktest.MustExec(t, ctx, pool, desktest.LoadMigrationSQL(t, migration))
	}
	var projectID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO desk_project (repo) VALUES ('proj-alpha')
		ON CONFLICT (repo) DO UPDATE SET repo = EXCLUDED.repo
		RETURNING project_id::text`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, pool, `
		UPDATE coordinator_settings
		SET control_level = 'a2', auto_stage = 'review', max_auto_risk = 'standard', chief_enabled = true
		WHERE id = 1`)
	desktest.MustExec(t, ctx, pool, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'Attention metrics task', 'local')`, taskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO item (task_id, repo) VALUES ($1, 'proj-alpha')`, taskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'plan')`, taskID)
	desktest.MustExec(t, ctx, pool, `INSERT INTO plan_part (task_id, plan_rev, part) VALUES ($1, 1, 'R1')`, taskID)

	var runID, sessionID, turnID, cardID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, started_at, wave_id)
		VALUES ($1, 1, 'R1', 'root', 'branch', 'base', $2, $3) RETURNING id`,
		taskID, now.Add(-10*time.Minute), waveID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO coordinator_session (project_key, profile_id, status)
		VALUES ('proj-alpha', 'chief', 'active') RETURNING id`).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO coordinator_turn (session_id, trigger_batch_id, trigger_kinds, trigger_rev, input_digest, status, started_at, ended_at)
		VALUES ($1, 'batch-1', '["task_attention"]', 1, 'digest-1', 'completed', $2, $3) RETURNING id`,
		sessionID, now.Add(-20*time.Second), now.Add(-18*time.Second)).Scan(&turnID); err != nil {
		t.Fatal(err)
	}
	// Card created 3s after attention creation, decided by human 1 hour later.
	if err := pool.QueryRow(ctx, `
		INSERT INTO coordinator_action_card (
			turn_id, kind, priority, risk_level, confidentiality, dedupe_key, state_digest,
			task_key, title, summary, status, decided_by, decided_at, created_at
		) VALUES (
			$1, 'escalation_l3', 2, 'low', 'public', 'att-card-1', 'digest-1',
			'VRN-1', 'Reply draft', 'Draft', 'accepted', 'operator:secret-bob', $2, $3
		) RETURNING id`,
		turnID, now.Add(time.Hour), now.Add(-17*time.Second)).Scan(&cardID); err != nil {
		t.Fatal(err)
	}

	l1 := seedAttentionLetter(t, ctx, pool, taskID, "secret-alice-1")
	l2 := seedAttentionLetter(t, ctx, pool, taskID, "secret-alice-2")
	l3 := seedAttentionLetter(t, ctx, pool, taskID, "secret-alice-3")
	l4 := seedAttentionLetter(t, ctx, pool, taskID, "secret-alice-4")

	desktest.MustExec(t, ctx, pool, `
		INSERT INTO task_attention (
			project_id, task_id, source_letter_id, source_actor_id, source_authorship, source_role,
			status, attempt_count, assigned_run_id, created_at
		) VALUES ($1, $2, $3, 'user:secret-alice', 'human_direct', 'member', 'pending', 0, $4, $5)`,
		projectID, taskID, l1, runID, now.Add(-15*time.Second))
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO task_attention (
			project_id, task_id, source_letter_id, source_actor_id, source_authorship, source_role,
			status, attempt_count, claim_token, claim_until, assigned_run_id, created_at
		) VALUES ($1, $2, $3, 'user:secret-alice', 'human_direct', 'member', 'claimed', 2, gen_random_uuid(), $4, $5, $6)`,
		projectID, taskID, l2, now.Add(-5*time.Second), runID, now.Add(-30*time.Second))
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO task_attention (
			project_id, task_id, source_letter_id, source_actor_id, source_authorship, source_role,
			status, attempt_count, assigned_run_id, chief_turn_id, action_card_id, created_at
		) VALUES ($1, $2, $3, 'user:secret-alice', 'human_direct', 'member', 'waiting_approval', 1, $4, $5, $6, $7)`,
		projectID, taskID, l3, runID, turnID, cardID, now.Add(-20*time.Second))
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO task_attention (
			project_id, task_id, source_letter_id, source_actor_id, source_authorship, source_role,
			status, attempt_count, assigned_run_id, outcome_kind, outcome_ref, created_at, completed_at
		) VALUES ($1, $2, $3, 'user:secret-alice', 'human_direct', 'member', 'completed', 3, $4, 'answered', 'vernier://self/this/-/letters/99', $5, $6)`,
		projectID, taskID, l4, runID, now.Add(-60*time.Second), now.Add(-59*time.Second))
}

func seedAttentionLetter(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID, externalID string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO message (account, thread_key, external_id)
		VALUES ('local', 'thread-1', $1) RETURNING id`, externalID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO letter (id, sender, title, body, private, status)
		VALUES ($1, 'Alice', 'Question', 'Please check', false, 'pending')`, id)
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO message_provenance (
			message_id, channel, sender_kind, author_principal_id,
			integrity, confidentiality, authorship
		) VALUES ($1, 'local', 'human', 'user:secret-alice', 'trusted', 'public', 'human_direct')`, id)
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)`, id, taskID)
	return id
}
