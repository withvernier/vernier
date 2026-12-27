package desk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestForNoKeyUpdateTriggers(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-067-")
	app := &App{db: pool}

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(trace, "067_for_no_key_update_triggers.sql") {
		t.Fatalf("migrate 067 err=%v trace=%v", err, trace)
	}

	assertLocks067IdempotentReapply(t, ctx, pool, app)
	assertLocks067TriggerDefinitions(t, ctx, pool)

	const taskID = "11111111-1111-1111-1111-111111111325"
	seedLocks067Fixture(t, ctx, pool, taskID)

	assertProtectPlanDoesNotBlockFKInserts(t, ctx, pool, taskID)
	reqID := assertValidateRequestDoesNotBlockFKInserts(t, ctx, pool, taskID)
	assertValidateAnswerDoesNotBlockFKInserts(t, ctx, pool, taskID, reqID)
}

func assertLocks067IdempotentReapply(t *testing.T, ctx context.Context, pool *pgxpool.Pool, app *App) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("sql", "migrations", "extra", "067_for_no_key_update_triggers.sql"))
	if err != nil {
		t.Fatalf("read 067 migration: %v", err)
	}
	if _, err := pool.Exec(ctx, string(raw)); err != nil {
		t.Fatalf("idempotent reapply of 067 failed: %v", err)
	}
	assertRepeatMigrateNoop(t, ctx, app)
}

func assertLocks067TriggerDefinitions(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, fn := range []string{"protect_plan", "validate_request", "validate_answer"} {
		var fnDef string
		err := pool.QueryRow(ctx, `
			SELECT pg_get_functiondef(p.oid)
			FROM pg_proc p
			JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = 'ctx_next' AND p.proname = $1`, fn).Scan(&fnDef)
		if err != nil {
			t.Fatalf("inspect %s: %v", fn, err)
		}
		upper := strings.ToUpper(fnDef)
		if !strings.Contains(upper, "FOR NO KEY UPDATE") {
			t.Fatalf("%s missing FOR NO KEY UPDATE:\n%s", fn, fnDef)
		}
		if strings.Contains(upper, "FOR UPDATE") {
			t.Fatalf("%s still contains FOR UPDATE:\n%s", fn, fnDef)
		}
		if fn == "validate_answer" {
			for _, token := range []string{"system:green_autopilot", "coordinator:chief", "project_member"} {
				if !strings.Contains(fnDef, token) {
					t.Fatalf("validate_answer lost %q from migration 044:\n%s", token, fnDef)
				}
			}
		}
	}
}

func seedLocks067Fixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string) {
	t.Helper()
	mustExec(t, ctx, pool, `
		INSERT INTO task (id, kind, title, owner_id)
		VALUES ($1, 'work', 'VRN-1325 lock test task', 'local')`, taskID)
	mustExec(t, ctx, pool, `
		INSERT INTO item (task_id, repo, branch)
		VALUES ($1, 'repoA', 'main')`, taskID)
	for _, code := range []string{"R1", "R2", "R3"} {
		mustExec(t, ctx, pool, `
			INSERT INTO criterion (task_id, code, revision, meaning)
			VALUES ($1, $2, 1, $3)`, taskID, code, "criterion "+code)
	}
	mustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'plan-1')`, taskID)
	for _, part := range []string{"R1", "R2", "R3"} {
		mustExec(t, ctx, pool, `
			INSERT INTO plan_part (task_id, plan_rev, part, target_branches)
			VALUES ($1, 1, $2, '{"repoA":"main"}'::jsonb)`, taskID, part)
		mustExec(t, ctx, pool, `
			INSERT INTO part_criterion (task_id, plan_rev, part, code, revision)
			VALUES ($1, 1, $2, $2, 1)`, taskID, part)
	}
	var planReqID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 1, NULL, 'local', 'agent', 'plan-1', '{}'::jsonb)
		RETURNING id`, taskID).Scan(&planReqID)
	if err != nil {
		t.Fatalf("insert plan review_request: %v", err)
	}
	mustExec(t, ctx, pool, `
		INSERT INTO decision (request_id, actor_id, verdict, reason)
		VALUES ($1, 'local', 'approve', 'approve plan 1')`, planReqID)
	// Prepare unpresented plan rev 2 for protect_plan trigger tests.
	mustExec(t, ctx, pool, `INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 2, 'plan-2')`, taskID)
}

func assertProtectPlanDoesNotBlockFKInserts(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string) {
	t.Helper()
	tx1, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx1 (protect_plan): %v", err)
	}
	defer tx1.Rollback(ctx)

	if _, err := tx1.Exec(ctx, `
		INSERT INTO plan_part (task_id, plan_rev, part, target_branches)
		VALUES ($1, 2, 'R1', '{"repoA":"main"}'::jsonb)`, taskID); err != nil {
		t.Fatalf("tx1 insert plan_part: %v", err)
	}

	assertConcurrentFKInsertsSucceed(t, ctx, pool, taskID, "R1", "/tmp/wt-r1", "feat/r1", "C_PP")
	assertConcurrentTaskTriggerBlocked(t, ctx, pool, `
		INSERT INTO plan_part (task_id, plan_rev, part, target_branches)
		VALUES ($1, 2, 'R2', '{"repoA":"main"}'::jsonb)`, taskID)

	if err := tx1.Commit(ctx); err != nil {
		t.Fatalf("commit tx1 (protect_plan): %v", err)
	}
}

func assertValidateRequestDoesNotBlockFKInserts(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string) int64 {
	t.Helper()
	tx1, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx1 (validate_request): %v", err)
	}
	defer tx1.Rollback(ctx)

	var reqID int64
	err = tx1.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 1, 'R1', 'local', 'agent', 'art-r1', '{"repoA":"deadbeef"}'::jsonb)
		RETURNING id`, taskID).Scan(&reqID)
	if err != nil {
		t.Fatalf("tx1 insert review_request: %v", err)
	}

	assertConcurrentFKInsertsSucceed(t, ctx, pool, taskID, "R2", "/tmp/wt-r2", "feat/r2", "C_VR")
	assertConcurrentTaskTriggerBlocked(t, ctx, pool, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 1, 'R2', 'local', 'agent', 'art-r2', '{"repoA":"cafebabe"}'::jsonb)`, taskID)

	if err := tx1.Commit(ctx); err != nil {
		t.Fatalf("commit tx1 (validate_request): %v", err)
	}
	return reqID
}

func assertValidateAnswerDoesNotBlockFKInserts(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string, reqID int64) {
	t.Helper()
	tx1, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx1 (validate_answer): %v", err)
	}
	defer tx1.Rollback(ctx)

	if _, err := tx1.Exec(ctx, `
		INSERT INTO decision (request_id, actor_id, verdict, reason)
		VALUES ($1, 'local', 'approve', 'approve r1')`, reqID); err != nil {
		t.Fatalf("tx1 insert decision: %v", err)
	}

	assertConcurrentFKInsertsSucceed(t, ctx, pool, taskID, "R3", "/tmp/wt-r3", "feat/r3", "C_VA")
	assertConcurrentTaskTriggerBlocked(t, ctx, pool, `
		INSERT INTO plan_part (task_id, plan_rev, part, target_branches)
		VALUES ($1, 2, 'R3', '{"repoA":"main"}'::jsonb)`, taskID)

	if err := tx1.Commit(ctx); err != nil {
		t.Fatalf("commit tx1 (validate_answer): %v", err)
	}
}

func assertConcurrentFKInsertsSucceed(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID, part, root, branch, critCode string) {
	t.Helper()
	tx2, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx2: %v", err)
	}
	defer tx2.Rollback(ctx)

	if _, err := tx2.Exec(ctx, `SET LOCAL lock_timeout = '1s'`); err != nil {
		t.Fatalf("set lock_timeout on tx2: %v", err)
	}
	if _, err := tx2.Exec(ctx, `
		INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder)
		VALUES ($1, 1, $2, $3, $4, '0000000', 'agent')`, taskID, part, root, branch); err != nil {
		t.Fatalf("parallel work_run FK insert blocked under FOR NO KEY UPDATE: %v", err)
	}
	if _, err := tx2.Exec(ctx, `
		INSERT INTO criterion (task_id, code, revision, meaning)
		VALUES ($1, $2, 1, 'parallel direct FK insert')`, taskID, critCode); err != nil {
		t.Fatalf("parallel criterion (direct task FK) insert blocked under FOR NO KEY UPDATE: %v", err)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatalf("commit tx2: %v", err)
	}
}

func assertConcurrentTaskTriggerBlocked(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	tx3, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx3: %v", err)
	}
	defer tx3.Rollback(ctx)

	if _, err := tx3.Exec(ctx, `SET LOCAL lock_timeout = '150ms'`); err != nil {
		t.Fatalf("set lock_timeout on tx3: %v", err)
	}
	_, err = tx3.Exec(ctx, query, args...)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("expected lock_not_available (55P03) for concurrent task trigger, got err=%v", err)
	}
}
