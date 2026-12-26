package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

var perf066ExpectedIndexes = []string{
	"idx_work_run_active_task_id",
	"idx_work_run_task_wave_started_desc",
	"idx_work_run_started_at_desc",
	"idx_review_request_plan_cover",
	"idx_review_request_part_latest_cover",
	"idx_review_request_part_requested_desc",
	"idx_decision_approved_request",
	"idx_decision_decided_at_desc",
	"idx_autonomy_audit_log_req_stage",
	"idx_coordinator_dispatch_work_run",
	"idx_coordinator_dispatch_task_part_plan_ended",
	"idx_coordinator_dispatch_resumed_by",
	"idx_coordinator_dispatch_created_status",
	"idx_coordinator_dispatch_key_part_plan_status",
	"idx_run_check_outcome_observed_run",
	"idx_run_check_outcome_failed_tree",
	"idx_run_telemetry_run_created_desc",
	"idx_letter_pending_id",
	"idx_letter_private_id",
	"idx_letter_linked_user_id",
	"idx_question_unanswered_letter",
	"idx_context_zones_blob_zone",
	"idx_git_proof_observed_at_desc",
	"idx_git_oob_commit_pending_detected_desc",
	"idx_task_attention_created_id",
	"idx_task_attention_open_id",
}

var perf066DroppedIndexes = []string{
	"idx_context_zones_zone",
	"run_check_outcome_by_part",
}

type perfPlanSpec struct {
	part     string
	critRev  int
	branch   string
}

func TestPerfViewsAndHotIndexes(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-066-")
	app := &App{db: pool}

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(trace, "066_perf_views_and_hot_indexes.sql") {
		t.Fatalf("migrate 066 err=%v trace=%v", err, trace)
	}

	assertPerf066IdempotentReapply(t, ctx, pool, app)
	assertPerf066IndexesAndFillfactor(t, ctx, pool)

	taskID, reqReviewID := seedPerfViewSemanticsFixture(t, ctx, pool)
	assertPerfViewSemantics(t, ctx, pool, taskID, reqReviewID)
	assertPerfViewExplainPlans(t, ctx, pool, taskID, reqReviewID)
}

func assertPerf066IdempotentReapply(t *testing.T, ctx context.Context, pool *pgxpool.Pool, app *App) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("sql", "migrations", "extra", "066_perf_views_and_hot_indexes.sql"))
	if err != nil {
		t.Fatalf("read 066 migration: %v", err)
	}
	if _, err := pool.Exec(ctx, string(raw)); err != nil {
		t.Fatalf("idempotent reapply of 066 failed: %v", err)
	}
	assertRepeatMigrateNoop(t, ctx, app)
}

func assertPerf066IndexesAndFillfactor(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT indexname FROM pg_indexes WHERE schemaname = 'ctx_next'`)
	if err != nil {
		t.Fatalf("query pg_indexes: %v", err)
	}
	defer rows.Close()

	present := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	for _, idx := range perf066ExpectedIndexes {
		if !present[idx] {
			t.Fatalf("expected index ctx_next.%s to exist in pg_indexes", idx)
		}
	}
	for _, idx := range perf066DroppedIndexes {
		if present[idx] {
			t.Fatalf("expected redundant index ctx_next.%s to be dropped", idx)
		}
	}

	var relopts []string
	err = pool.QueryRow(ctx, `
		SELECT COALESCE(c.reloptions, '{}')
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'ctx_next' AND c.relname = 'desk_meta'`).Scan(&relopts)
	if err != nil {
		t.Fatalf("query desk_meta reloptions: %v", err)
	}
	if !slices.Contains(relopts, "fillfactor=50") {
		t.Fatalf("expected desk_meta reloptions to include fillfactor=50, got %v", relopts)
	}
}

func seedPerfViewSemanticsFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) (string, int64) {
	t.Helper()
	const taskID = "11111111-1111-1111-1111-111111111315"
	mustExec(t, ctx, pool, `
		INSERT INTO task (id, kind, title, owner_id)
		VALUES ($1, 'work', 'VRN-1315 view semantics task', 'local')`, taskID)
	mustExec(t, ctx, pool, `
		INSERT INTO item (task_id, repo, branch)
		VALUES ($1, 'repoA', 'main')`, taskID)

	for _, part := range []string{"R1", "R2", "R3", "R4", "R5", "R6", "R7"} {
		mustExec(t, ctx, pool, `
			INSERT INTO criterion (task_id, code, revision, meaning)
			VALUES ($1, $2, 1, $3)`, taskID, part, "criterion "+part+" v1")
	}
	mustExec(t, ctx, pool, `
		INSERT INTO criterion (task_id, code, revision, meaning)
		VALUES ($1, 'R2', 2, 'criterion R2 v2')`, taskID)

	// Plan rev 1 (approved): R1..R7 all at rev 1, branch main.
	plan1Req := createPerfTestPlan(t, ctx, pool, taskID, 1, []perfPlanSpec{
		{"R1", 1, "main"}, {"R2", 1, "main"}, {"R3", 1, "main"},
		{"R4", 1, "main"}, {"R5", 1, "main"}, {"R6", 1, "main"}, {"R7", 1, "main"},
	})
	approvePerfTestRequest(t, ctx, pool, plan1Req, "approve")

	// Submissions on rev 1: R1, R2, R3, R7 approved; R4 pending review; R5 returned; R6 missing.
	for _, part := range []string{"R1", "R2", "R3", "R7"} {
		reqID := submitPerfTestPart(t, ctx, pool, taskID, 1, part, "art-"+part+"-v1")
		approvePerfTestRequest(t, ctx, pool, reqID, "approve")
	}
	reqR4 := submitPerfTestPart(t, ctx, pool, taskID, 1, "R4", "art-R4-v1")
	reqR5 := submitPerfTestPart(t, ctx, pool, taskID, 1, "R5", "art-R5-v1")
	approvePerfTestRequest(t, ctx, pool, reqR5, "return")

	// Verify rev 1 snapshot before advancing plan revisions.
	assertCurrentPartStates(t, ctx, pool, taskID, map[string]string{
		"R1": "accepted", "R2": "accepted", "R3": "accepted",
		"R4": "review", "R5": "returned", "R6": "missing", "R7": "accepted",
	})
	assertInboxContainsExactly(t, ctx, pool, taskID, []int64{reqR4})
	assertAcceptedInputParts(t, ctx, pool, taskID, []string{"R1", "R2", "R3", "R7"})

	// Plan rev 2 (approved):
	// - R1, R4, R5, R6 unchanged
	// - R2 criterion changed to rev 2
	// - R3 target_branches changed to release
	// - R7 omitted (intervening plan without R7 -> prev_pp IS NULL)
	plan2Req := createPerfTestPlan(t, ctx, pool, taskID, 2, []perfPlanSpec{
		{"R1", 1, "main"}, {"R2", 2, "main"}, {"R3", 1, "release"},
		{"R4", 1, "main"}, {"R5", 1, "main"}, {"R6", 1, "main"},
	})
	approvePerfTestRequest(t, ctx, pool, plan2Req, "approve")

	assertCurrentPartStates(t, ctx, pool, taskID, map[string]string{
		"R1": "accepted", "R2": "stale", "R3": "stale",
		"R4": "resubmit", "R5": "returned", "R6": "missing",
	})
	assertInboxContainsExactly(t, ctx, pool, taskID, nil)
	assertAcceptedInputParts(t, ctx, pool, taskID, []string{"R1"})

	// Plan rev 3 (approved):
	// - R1 stays unchanged across rev 1..3 -> still accepted
	// - R2 reverted back to rev 1 -> still stale because intervening rev 2 differed
	// - R7 re-added with original rev 1 basis -> stale because omitted in intervening rev 2
	plan3Req := createPerfTestPlan(t, ctx, pool, taskID, 3, []perfPlanSpec{
		{"R1", 1, "main"}, {"R2", 1, "main"}, {"R3", 1, "release"},
		{"R4", 1, "main"}, {"R5", 1, "main"}, {"R6", 1, "main"}, {"R7", 1, "main"},
	})
	approvePerfTestRequest(t, ctx, pool, plan3Req, "approve")

	reqR6v3 := submitPerfTestPart(t, ctx, pool, taskID, 3, "R6", "art-R6-v3")
	return taskID, reqR6v3
}

func assertPerfViewSemantics(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string, reqR6v3 int64) {
	t.Helper()
	assertCurrentPartStates(t, ctx, pool, taskID, map[string]string{
		"R1": "accepted",
		"R2": "stale",
		"R3": "stale",
		"R4": "resubmit",
		"R5": "returned",
		"R6": "review",
		"R7": "stale",
	})
	assertInboxContainsExactly(t, ctx, pool, taskID, []int64{reqR6v3})
	assertAcceptedInputParts(t, ctx, pool, taskID, []string{"R1"})

	// Verify single-row inbox lookup matches reqR6v3.
	var gotID int64
	var gotPart string
	if err := pool.QueryRow(ctx, `SELECT id, part FROM inbox WHERE id = $1`, reqR6v3).Scan(&gotID, &gotPart); err != nil {
		t.Fatalf("inbox single-row lookup failed: %v", err)
	}
	if gotID != reqR6v3 || gotPart != "R6" {
		t.Fatalf("inbox single-row lookup got (%d, %q), want (%d, R6)", gotID, gotPart, reqR6v3)
	}

	// Present an unapproved plan rev 4: plan request must appear in inbox while
	// current_part remains anchored to approved plan rev 3.
	plan4Req := createPerfTestPlan(t, ctx, pool, taskID, 4, []perfPlanSpec{
		{"R1", 1, "main"}, {"R6", 1, "main"},
	})
	assertInboxContainsExactly(t, ctx, pool, taskID, []int64{plan4Req})
	assertAcceptedInputParts(t, ctx, pool, taskID, []string{"R1"})
}

func assertPerfViewExplainPlans(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string, reqR6v3 int64) {
	t.Helper()
	// Seed additional tasks so the planner has realistic cardinality and chooses indexed plans.
	for i := 1; i <= 40; i++ {
		tid := fmt.Sprintf("22222222-2222-2222-2222-%012d", i)
		mustExec(t, ctx, pool, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', $2, 'local')`, tid, fmt.Sprintf("BG task %d", i))
		mustExec(t, ctx, pool, `INSERT INTO item (task_id, repo, branch) VALUES ($1, 'repoA', 'main')`, tid)
		mustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'bg c1')`, tid)
		pReq := createPerfTestPlan(t, ctx, pool, tid, 1, []perfPlanSpec{{"R1", 1, "main"}})
		approvePerfTestRequest(t, ctx, pool, pReq, "approve")
		subReq := submitPerfTestPart(t, ctx, pool, tid, 1, "R1", fmt.Sprintf("bg-art-%d", i))
		approvePerfTestRequest(t, ctx, pool, subReq, "approve")
	}
	mustExec(t, ctx, pool, `ANALYZE`)

	// Create a fresh reviewable submission on a background task at rev 1 (current_plan = approved_plan)
	// so inbox WHERE id = $1 exercises the part-review branch.
	const probeTask = "33333333-3333-3333-3333-000000000001"
	mustExec(t, ctx, pool, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'Probe inbox task', 'local')`, probeTask)
	mustExec(t, ctx, pool, `INSERT INTO item (task_id, repo, branch) VALUES ($1, 'repoA', 'main')`, probeTask)
	mustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'probe c1')`, probeTask)
	probePlan := createPerfTestPlan(t, ctx, pool, probeTask, 1, []perfPlanSpec{{"R1", 1, "main"}})
	approvePerfTestRequest(t, ctx, pool, probePlan, "approve")
	probeSub := submitPerfTestPart(t, ctx, pool, probeTask, 1, "R1", "probe-art")
	mustExec(t, ctx, pool, `ANALYZE`)

	inboxPlan := explainJSON(t, ctx, pool, `SELECT * FROM inbox WHERE id = $1`, probeSub)
	assertPerfPlanHasNoStalePartBasisAgg(t, "inbox WHERE id = $1", inboxPlan)

	currentPartPlan := explainJSON(t, ctx, pool, `SELECT * FROM current_part WHERE task_id = $1 AND part = 'R1'`, taskID)
	assertPerfPlanHasNoStalePartBasisAgg(t, "current_part WHERE task_id = $1", currentPartPlan)
	assertPlanUsesIndexOn(t, "current_part WHERE task_id = $1", currentPartPlan, "part_criterion_pkey")
	assertPlanUsesIndexOn(t, "current_part WHERE task_id = $1", currentPartPlan, "plan_part_pkey")

	acceptedPlan := explainJSON(t, ctx, pool, `SELECT * FROM accepted_input_version WHERE task_id = $1`, taskID)
	assertPerfPlanHasNoStalePartBasisAgg(t, "accepted_input_version WHERE task_id = $1", acceptedPlan)
	_ = reqR6v3
}

func explainJSON(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) []map[string]any {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx for EXPLAIN: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatalf("SET LOCAL enable_seqscan = off: %v", err)
	}
	var raw string
	if err := tx.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %q failed: %v", query, err)
	}
	var parsed []map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("parse EXPLAIN JSON for %q: %v\n%s", query, err, raw)
	}
	return parsed
}

func assertPerfPlanHasNoStalePartBasisAgg(t *testing.T, label string, planDocs []map[string]any) {
	t.Helper()
	var walk func(node map[string]any, insideStaleSubPlan bool)
	walk = func(node map[string]any, insideStaleSubPlan bool) {
		nodeType, _ := node["Node Type"].(string)
		strategy, _ := node["Strategy"].(string)
		filter, _ := node["Filter"].(string)
		subplanName, _ := node["Subplan Name"].(string)
		inStale := insideStaleSubPlan || (strings.HasPrefix(subplanName, "SubPlan") && strings.Contains(filter, "IS DISTINCT FROM"))
		if inStale && nodeType == "Aggregate" && (strategy == "Hashed" || strategy == "Sorted") {
			t.Fatalf("%s: stale EXISTS SubPlan materialized %s (%s) over part_basis: %+v", label, nodeType, strategy, node)
		}
		if nodeType == "Seq Scan" {
			rel, _ := node["Relation Name"].(string)
			if rel == "plan_part" || rel == "part_criterion" || rel == "review_request" {
				t.Fatalf("%s: unexpected Seq Scan on %s: %+v", label, rel, node)
			}
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if cm, ok := child.(map[string]any); ok {
					walk(cm, inStale)
				}
			}
		}
	}
	for _, doc := range planDocs {
		if root, ok := doc["Plan"].(map[string]any); ok {
			walk(root, false)
		}
	}
}

func assertPlanUsesIndexOn(t *testing.T, label string, planDocs []map[string]any, wantIndex string) {
	t.Helper()
	found := false
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if idx, _ := node["Index Name"].(string); idx == wantIndex {
			found = true
			return
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if cm, ok := child.(map[string]any); ok {
					walk(cm)
				}
			}
		}
	}
	for _, doc := range planDocs {
		if root, ok := doc["Plan"].(map[string]any); ok {
			walk(root)
		}
	}
	if !found {
		t.Fatalf("%s: expected query plan to use index %q", label, wantIndex)
	}
}

func createPerfTestPlan(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string, rev int, specs []perfPlanSpec) int64 {
	t.Helper()
	bodyRef := fmt.Sprintf("plan-%s-v%d", taskID, rev)
	mustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, $2, $3)`, taskID, rev, bodyRef)
	for _, s := range specs {
		branches := fmt.Sprintf(`{"repoA":%q}`, s.branch)
		mustExec(t, ctx, pool, `
			INSERT INTO plan_part (task_id, plan_rev, part, target_branches)
			VALUES ($1, $2, $3, $4::jsonb)`, taskID, rev, s.part, branches)
		mustExec(t, ctx, pool, `
			INSERT INTO part_criterion (task_id, plan_rev, part, code, revision)
			VALUES ($1, $2, $3, $4, $5)`, taskID, rev, s.part, s.part, s.critRev)
	}
	var reqID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref)
		VALUES ($1, $2, NULL, 'local', 'agent', $3)
		RETURNING id`, taskID, rev, bodyRef).Scan(&reqID)
	if err != nil {
		t.Fatalf("insert plan review_request rev=%d: %v", rev, err)
	}
	return reqID
}

func submitPerfTestPart(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string, rev int, part, artRef string) int64 {
	t.Helper()
	var reqID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, $2, $3, 'local', 'agent', $4, jsonb_build_object('repoA', repeat('a', 40)))
		RETURNING id`, taskID, rev, part, artRef).Scan(&reqID)
	if err != nil {
		t.Fatalf("insert part submission (%s rev %d): %v", part, rev, err)
	}
	return reqID
}

func approvePerfTestRequest(t *testing.T, ctx context.Context, pool *pgxpool.Pool, reqID int64, verdict string) {
	t.Helper()
	mustExec(t, ctx, pool, `
		INSERT INTO decision (request_id, actor_id, verdict, reason)
		VALUES ($1, 'local', $2, 'test verdict')`, reqID, verdict)
}

func assertCurrentPartStates(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string, want map[string]string) {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT part, state FROM current_part WHERE task_id = $1`, taskID)
	if err != nil {
		t.Fatalf("query current_part: %v", err)
	}
	defer rows.Close()
	got := make(map[string]string)
	for rows.Next() {
		var part, state string
		if err := rows.Scan(&part, &state); err != nil {
			t.Fatal(err)
		}
		got[part] = state
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("current_part count mismatch: got=%v want=%v", got, want)
	}
	for part, wantState := range want {
		if got[part] != wantState {
			t.Fatalf("current_part[%s] = %q, want %q (all=%v)", part, got[part], wantState, got)
		}
	}
}

func assertInboxContainsExactly(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string, want []int64) {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT id FROM inbox WHERE task_id = $1 ORDER BY id`, taskID)
	if err != nil {
		t.Fatalf("query inbox: %v", err)
	}
	defer rows.Close()
	var got []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("inbox for task %s = %v, want %v", taskID, got, want)
	}
}

func assertAcceptedInputParts(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string, want []string) {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT part FROM accepted_input_version WHERE task_id = $1 ORDER BY part`, taskID)
	if err != nil {
		t.Fatalf("query accepted_input_version: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var part string
		if err := rows.Scan(&part); err != nil {
			t.Fatal(err)
		}
		got = append(got, part)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("accepted_input_version for task %s = %v, want %v", taskID, got, want)
	}
}
