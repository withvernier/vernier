package desk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

type projectionPartSnapshot struct {
	TaskID         string
	PlanRev        int
	Part           string
	TargetBranches string
	RequiredChecks []string
	Criteria       string
	RequestID      int64
	HasRequest     bool
	Commits        string
	Verdict        string
	State          string
}

type projectionPlanSnapshot struct {
	TaskID    string
	PlanRev   int
	RequestID int64
	Verdict   string
}

func TestStateProjectionsEquivalenceBackfillAndExplain(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-068-")
	app := &App{db: pool}

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(trace, "068_state_projections.sql") {
		t.Fatalf("migrate 068 err=%v trace=%v", err, trace)
	}

	assertStateProjectionsSchemaAndIdempotency(t, ctx, pool, app)

	// 1. Seed a comprehensive multi-revision lifecycle across all part states:
	// accepted, stale (criterion changed & reverted), stale (branch changed),
	// resubmit, returned, review, missing, stale (omitted then re-added),
	// plus unapproved / returned plan revisions and re-submission after stale.
	taskID, reqR6v3 := seedPerfViewSemanticsFixture(t, ctx, pool)
	assertPerfViewSemantics(t, ctx, pool, taskID, reqR6v3)
	assertProjectionsMatchCanonicalSQL(t, ctx, pool, "after multi-rev lifecycle")

	// 2. Return plan rev 4 (opened inside assertPerfViewSemantics) and verify
	// approved_plan stays at rev 3 while current_plan moves to rev 4 returned.
	var plan4ReqID int64
	if err := pool.QueryRow(ctx, `SELECT request_id FROM current_plan WHERE task_id = $1`, taskID).Scan(&plan4ReqID); err != nil {
		t.Fatalf("read plan4 request_id: %v", err)
	}
	approvePerfTestRequest(t, ctx, pool, plan4ReqID, "return")
	assertProjectionsMatchCanonicalSQL(t, ctx, pool, "after returning plan rev 4")

	// 3. Approve plan rev 5 (same R1..R7 basis as rev 3), then resubmit stale R2
	// and approve it -> R2 transitions stale -> review -> accepted.
	plan5Req := createPerfTestPlan(t, ctx, pool, taskID, 5, []perfPlanSpec{
		{"R1", 1, "main"}, {"R2", 1, "main"}, {"R3", 1, "release"},
		{"R4", 1, "main"}, {"R5", 1, "main"}, {"R6", 1, "main"}, {"R7", 1, "main"},
	})
	approvePerfTestRequest(t, ctx, pool, plan5Req, "approve")
	assertProjectionsMatchCanonicalSQL(t, ctx, pool, "after approving plan rev 5")

	reqR2v5 := submitPerfTestPart(t, ctx, pool, taskID, 5, "R2", "art-R2-v5")
	assertCurrentPartStates(t, ctx, pool, taskID, map[string]string{
		"R1": "accepted", "R2": "review", "R3": "stale",
		"R4": "resubmit", "R5": "returned", "R6": "resubmit", "R7": "stale",
	})
	assertInboxContainsExactly(t, ctx, pool, taskID, []int64{reqR2v5})
	assertProjectionsMatchCanonicalSQL(t, ctx, pool, "after resubmitting R2 on plan rev 5")

	approvePerfTestRequest(t, ctx, pool, reqR2v5, "approve")
	assertCurrentPartStates(t, ctx, pool, taskID, map[string]string{
		"R1": "accepted", "R2": "accepted", "R3": "stale",
		"R4": "resubmit", "R5": "returned", "R6": "resubmit", "R7": "stale",
	})
	assertProjectionsMatchCanonicalSQL(t, ctx, pool, "after approving resubmitted R2")

	// 4. Verify MVCC transactional rollback leaves zero ghost state in projections.
	assertStateProjectionsMVCCRollback(t, ctx, pool, taskID)

	// 5. Verify idempotent backfill on pre-populated multi-revision database.
	reapplyMigration068(t, ctx, pool)
	assertProjectionsMatchCanonicalSQL(t, ctx, pool, "after idempotent backfill reapply")

	// 6. Seed additional tasks and verify EXPLAIN uses O(1) projection indexes
	// (task_plan_head_pkey / part_state_projection_pkey / idx_part_state_projection_review)
	// with zero Seq Scan on base tables and zero Aggregate/Sort in current_part/current_plan.
	assertStateProjectionsExplainPlans(t, ctx, pool, taskID)
}

func assertStateProjectionsSchemaAndIdempotency(t *testing.T, ctx context.Context, pool *pgxpool.Pool, app *App) {
	t.Helper()
	reapplyMigration068(t, ctx, pool)
	assertRepeatMigrateNoop(t, ctx, app)

	for _, table := range []string{"task_plan_head", "part_state_projection"} {
		var relopts []string
		err := pool.QueryRow(ctx, `
			SELECT COALESCE(c.reloptions, '{}')
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'ctx_next' AND c.relname = $1`, table).Scan(&relopts)
		if err != nil {
			t.Fatalf("query reloptions for %s: %v", table, err)
		}
		if !slices.Contains(relopts, "fillfactor=80") {
			t.Fatalf("expected %s fillfactor=80, got %v", table, relopts)
		}
	}
}

func reapplyMigration068(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("sql", "migrations", "extra", "068_state_projections.sql"))
	if err != nil {
		t.Fatalf("read 068 migration: %v", err)
	}
	if _, err := pool.Exec(ctx, string(raw)); err != nil {
		t.Fatalf("idempotent reapply of 068 failed: %v", err)
	}
}

func assertStateProjectionsMVCCRollback(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string) {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rollback tx: %v", err)
	}
	var rolledReq int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 5, 'R3', 'local', 'agent', 'art-R3-rollback', jsonb_build_object('repoA', repeat('b', 40)))
		RETURNING id`, taskID).Scan(&rolledReq); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("insert R3 in rollback tx: %v", err)
	}
	var inTxState string
	if err := tx.QueryRow(ctx, `SELECT state FROM current_part WHERE task_id = $1 AND part = 'R3'`, taskID).Scan(&inTxState); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("read R3 state inside tx: %v", err)
	}
	if inTxState != "review" {
		_ = tx.Rollback(ctx)
		t.Fatalf("in-tx current_part[R3] = %q, want review", inTxState)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback tx: %v", err)
	}
	var afterState string
	if err := pool.QueryRow(ctx, `SELECT state FROM current_part WHERE task_id = $1 AND part = 'R3'`, taskID).Scan(&afterState); err != nil {
		t.Fatalf("read R3 state after rollback: %v", err)
	}
	if afterState != "stale" {
		t.Fatalf("post-rollback current_part[R3] = %q, want stale (req=%d leaked)", afterState, rolledReq)
	}
}

func assertProjectionsMatchCanonicalSQL(t *testing.T, ctx context.Context, pool *pgxpool.Pool, phase string) {
	t.Helper()
	gotCurPlan := loadPlanSnapshots(t, ctx, pool, `
		SELECT task_id::text, plan_rev, request_id, COALESCE(verdict, '')
		FROM current_plan ORDER BY task_id`)
	wantCurPlan := loadPlanSnapshots(t, ctx, pool, `
		SELECT DISTINCT ON (r.task_id) r.task_id::text, r.plan_rev, r.id, COALESCE(d.verdict, '')
		FROM review_request r
		LEFT JOIN decision d ON d.request_id = r.id
		WHERE r.part IS NULL
		ORDER BY r.task_id, r.plan_rev DESC`)
	if !slices.Equal(gotCurPlan, wantCurPlan) {
		t.Fatalf("%s: current_plan mismatch\ngot:  %+v\nwant: %+v", phase, gotCurPlan, wantCurPlan)
	}

	gotAppPlan := loadPlanSnapshots(t, ctx, pool, `
		SELECT task_id::text, plan_rev, request_id, 'approve'
		FROM approved_plan ORDER BY task_id`)
	wantAppPlan := loadPlanSnapshots(t, ctx, pool, `
		SELECT DISTINCT ON (r.task_id) r.task_id::text, r.plan_rev, r.id, 'approve'
		FROM review_request r
		JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
		WHERE r.part IS NULL
		ORDER BY r.task_id, r.plan_rev DESC`)
	if !slices.Equal(gotAppPlan, wantAppPlan) {
		t.Fatalf("%s: approved_plan mismatch\ngot:  %+v\nwant: %+v", phase, gotAppPlan, wantAppPlan)
	}

	gotParts := loadPartSnapshots(t, ctx, pool, `
		SELECT task_id::text, plan_rev, part, target_branches::text, required_checks,
		       criteria::text, COALESCE(request_id, 0), request_id IS NOT NULL,
		       COALESCE(commits::text, ''), COALESCE(verdict, ''), state
		FROM current_part
		ORDER BY task_id, part`)
	wantParts := loadPartSnapshots(t, ctx, pool, `
		WITH app AS (
			SELECT DISTINCT ON (r.task_id) r.task_id, r.plan_rev
			FROM review_request r
			JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
			WHERE r.part IS NULL
			ORDER BY r.task_id, r.plan_rev DESC
		),
		basis AS (
			SELECT pp.task_id, pp.plan_rev, pp.part, pp.target_branches, pp.required_checks,
			       jsonb_object_agg(pc.code, pc.revision) AS criteria
			FROM app
			JOIN plan_part pp USING (task_id, plan_rev)
			JOIN part_criterion pc USING (task_id, plan_rev, part)
			GROUP BY pp.task_id, pp.plan_rev, pp.part
		)
		SELECT b.task_id::text, b.plan_rev, b.part, b.target_branches::text, b.required_checks,
		       b.criteria::text, COALESCE(r.id, 0), r.id IS NOT NULL,
		       COALESCE(r.commits::text, ''), COALESCE(d.verdict, ''),
		       CASE WHEN r.id IS NULL THEN 'missing'
		            WHEN r.plan_rev < b.plan_rev AND EXISTS (
		                SELECT 1
		                FROM review_request q
		                JOIN decision dq ON dq.request_id = q.id AND dq.verdict = 'approve'
		                LEFT JOIN plan_part prev_pp
		                  ON prev_pp.task_id = q.task_id AND prev_pp.plan_rev = q.plan_rev AND prev_pp.part = b.part
		                WHERE q.task_id = b.task_id AND q.part IS NULL
		                  AND q.plan_rev >= r.plan_rev AND q.plan_rev < b.plan_rev
		                  AND (
		                      prev_pp.target_branches IS DISTINCT FROM b.target_branches
		                      OR (
		                          SELECT jsonb_object_agg(pc.code, pc.revision)
		                          FROM part_criterion pc
		                          WHERE pc.task_id = q.task_id AND pc.plan_rev = q.plan_rev AND pc.part = b.part
		                      ) IS DISTINCT FROM b.criteria
		                  )
		            ) THEN 'stale'
		            WHEN d.verdict = 'approve' THEN 'accepted'
		            WHEN d.verdict = 'return' THEN 'returned'
		            WHEN r.plan_rev <> b.plan_rev THEN 'resubmit'
		            ELSE 'review' END AS state
		FROM basis b
		LEFT JOIN LATERAL (
			SELECT * FROM review_request x
			WHERE x.task_id = b.task_id AND x.part = b.part
			ORDER BY x.id DESC LIMIT 1
		) r ON true
		LEFT JOIN decision d ON d.request_id = r.id
		ORDER BY b.task_id, b.part`)

	if len(gotParts) != len(wantParts) {
		t.Fatalf("%s: current_part row count = %d, want %d", phase, len(gotParts), len(wantParts))
	}
	for i := range gotParts {
		if gotParts[i].TaskID != wantParts[i].TaskID ||
			gotParts[i].PlanRev != wantParts[i].PlanRev ||
			gotParts[i].Part != wantParts[i].Part ||
			gotParts[i].TargetBranches != wantParts[i].TargetBranches ||
			!slices.Equal(gotParts[i].RequiredChecks, wantParts[i].RequiredChecks) ||
			gotParts[i].Criteria != wantParts[i].Criteria ||
			gotParts[i].RequestID != wantParts[i].RequestID ||
			gotParts[i].HasRequest != wantParts[i].HasRequest ||
			gotParts[i].Commits != wantParts[i].Commits ||
			gotParts[i].Verdict != wantParts[i].Verdict ||
			gotParts[i].State != wantParts[i].State {
			t.Fatalf("%s: current_part[%d] mismatch\ngot:  %+v\nwant: %+v", phase, i, gotParts[i], wantParts[i])
		}
	}
}

func loadPlanSnapshots(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string) []projectionPlanSnapshot {
	t.Helper()
	rows, err := pool.Query(ctx, query)
	if err != nil {
		t.Fatalf("query plan snapshot: %v", err)
	}
	defer rows.Close()
	var out []projectionPlanSnapshot
	for rows.Next() {
		var s projectionPlanSnapshot
		if err := rows.Scan(&s.TaskID, &s.PlanRev, &s.RequestID, &s.Verdict); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func loadPartSnapshots(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string) []projectionPartSnapshot {
	t.Helper()
	rows, err := pool.Query(ctx, query)
	if err != nil {
		t.Fatalf("query part snapshot: %v", err)
	}
	defer rows.Close()
	var out []projectionPartSnapshot
	for rows.Next() {
		var s projectionPartSnapshot
		if err := rows.Scan(
			&s.TaskID, &s.PlanRev, &s.Part, &s.TargetBranches, &s.RequiredChecks,
			&s.Criteria, &s.RequestID, &s.HasRequest, &s.Commits, &s.Verdict, &s.State,
		); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertStateProjectionsExplainPlans(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string) {
	t.Helper()
	for i := 1; i <= 50; i++ {
		tid := fmt.Sprintf("44444444-4444-4444-4444-%012d", i)
		mustExec(t, ctx, pool, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', $2, 'local')`, tid, fmt.Sprintf("Proj task %d", i))
		mustExec(t, ctx, pool, `INSERT INTO item (task_id, repo, branch) VALUES ($1, 'repoA', 'main')`, tid)
		mustExec(t, ctx, pool, `INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'proj c1')`, tid)
		pReq := createPerfTestPlan(t, ctx, pool, tid, 1, []perfPlanSpec{{"R1", 1, "main"}})
		approvePerfTestRequest(t, ctx, pool, pReq, "approve")
		subReq := submitPerfTestPart(t, ctx, pool, tid, 1, "R1", fmt.Sprintf("proj-art-%d", i))
		if i < 50 {
			approvePerfTestRequest(t, ctx, pool, subReq, "approve")
		}
	}
	mustExec(t, ctx, pool, `ANALYZE`)

	curPlanExplain := explainJSON(t, ctx, pool, `SELECT * FROM current_plan WHERE task_id = $1`, taskID)
	assertPlanUsesIndexOn(t, "current_plan WHERE task_id = $1", curPlanExplain, "task_plan_head_pkey")
	assertPlanHasNoNodeTypes(t, "current_plan WHERE task_id = $1", curPlanExplain, "Seq Scan", "Aggregate", "Sort", "Unique")

	appPlanExplain := explainJSON(t, ctx, pool, `SELECT * FROM approved_plan WHERE task_id = $1`, taskID)
	assertPlanUsesAnyIndexOn(t, "approved_plan WHERE task_id = $1", appPlanExplain, "task_plan_head_pkey", "idx_task_plan_head_approved")
	assertPlanHasNoNodeTypes(t, "approved_plan WHERE task_id = $1", appPlanExplain, "Seq Scan", "Aggregate", "Sort", "Unique")

	curPartExplain := explainJSON(t, ctx, pool, `SELECT * FROM current_part WHERE task_id = $1 AND part = 'R1'`, taskID)
	assertPlanUsesIndexOn(t, "current_part WHERE task_id = $1 AND part = 'R1'", curPartExplain, "part_state_projection_pkey")
	assertPlanHasNoNodeTypes(t, "current_part WHERE task_id = $1 AND part = 'R1'", curPartExplain, "Seq Scan", "Aggregate", "Sort", "SubPlan")

	inboxExplain := explainJSON(t, ctx, pool, `SELECT * FROM inbox`)
	assertPlanHasNoRelationScan(t, "inbox", inboxExplain, "plan_part", "part_criterion", "decision")
}

func assertPlanUsesAnyIndexOn(t *testing.T, label string, planDocs []map[string]any, wantIndexes ...string) {
	t.Helper()
	found := false
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if idx, _ := node["Index Name"].(string); slices.Contains(wantIndexes, idx) {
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
		t.Fatalf("%s: expected query plan to use one of indexes %v", label, wantIndexes)
	}
}

func assertPlanHasNoNodeTypes(t *testing.T, label string, planDocs []map[string]any, forbidden ...string) {
	t.Helper()
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		if slices.Contains(forbidden, nodeType) {
			t.Fatalf("%s: unexpected plan node %q: %+v", label, nodeType, node)
		}
		if subplan, _ := node["Subplan Name"].(string); subplan != "" && slices.Contains(forbidden, "SubPlan") {
			t.Fatalf("%s: unexpected SubPlan %q: %+v", label, subplan, node)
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
}

func assertPlanHasNoRelationScan(t *testing.T, label string, planDocs []map[string]any, forbiddenRels ...string) {
	t.Helper()
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		rel, _ := node["Relation Name"].(string)
		for _, f := range forbiddenRels {
			if strings.EqualFold(rel, f) {
				t.Fatalf("%s: unexpected scan on base relation %q: %+v", label, rel, node)
			}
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
}
