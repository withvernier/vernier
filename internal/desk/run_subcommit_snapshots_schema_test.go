package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
)

const (
	migration060Name = "060_run_subcommit_snapshots.sql"
	migration063Name = "063_reconcile_run_live_snapshot.sql"
)

type snapshotTestFixture struct {
	taskID string
	runID  int64
	run2ID int64
	repo   string
	part   string
}

func seedSnapshotTestFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) snapshotTestFixture {
	t.Helper()
	taskID := "60606060-6060-6060-6060-606060606060"
	repo := "vernier"
	part := "R2"
	baseSHA := strings.Repeat("a", 40)

	mustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Sub-commit snapshots PG17 test', 'local')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, $2, 'main')", taskID, repo)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'plan-v1')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, $2, $3::jsonb)", taskID, part, `{"vernier":"main"}`)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R3', $2::jsonb)", taskID, `{"vernier":"main"}`)

	var runID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, allowed_paths)
		VALUES ($1, 1, $2, '/tmp/wt-r2', 'feat/r2', $3, 'worker-r2', '["a.go","b.go"]'::jsonb)
		RETURNING id`, taskID, part, baseSHA).Scan(&runID); err != nil {
		t.Fatalf("insert work_run 1: %v", err)
	}
	var run2ID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder, ended_at, outcome)
		VALUES ($1, 1, 'R3', '/tmp/wt-r3', 'feat/r3', $2, 'worker-r3', clock_timestamp(), 'stopped')
		RETURNING id`, taskID, baseSHA).Scan(&run2ID); err != nil {
		t.Fatalf("insert work_run 2: %v", err)
	}
	return snapshotTestFixture{taskID: taskID, runID: runID, run2ID: run2ID, repo: repo, part: part}
}

func assertSnapshotPGCode(t *testing.T, err error, wantCode string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != wantCode {
		t.Fatalf("expected PostgreSQL SQLSTATE %s, got err=%v", wantCode, err)
	}
}

func TestRunSubcommitSnapshotsMigrationAndUpgrade(t *testing.T) {
	ctx := t.Context()
	app := migrateHistoricalDesk(t, 59)
	pool := app.db

	assertRowInt(t, ctx, pool, `SELECT current_setting('server_version_num')::integer / 10000`, 17)
	assertRowInt(t, ctx, pool, `SELECT (to_regclass('ctx_next.run_write_blob_snapshot') IS NULL)::int`, 1)
	assertRowInt(t, ctx, pool, `SELECT (to_regclass('ctx_next.run_live_snapshot') IS NULL)::int`, 1)

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(trace, migration060Name) || !slices.Contains(trace, migration063Name) {
		t.Fatalf("apply %s/%s: trace=%v err=%v", migration060Name, migration063Name, trace, err)
	}
	assertNoDuplicateMigrations(t, trace)
	assertRepeatMigrateNoop(t, ctx, app)

	assertTablesExist(t, ctx, pool,
		"ctx_next.run_write_blob_snapshot",
		"ctx_next.run_live_snapshot",
		"ctx_next.idx_run_write_blob_snapshot_run_file_seq",
		"ctx_next.idx_run_write_blob_snapshot_task_part",
		"ctx_next.idx_run_live_snapshot_run_seq",
		"ctx_next.idx_run_live_snapshot_task_part",
		"ctx_next.idx_run_live_snapshot_repo_tree",
	)
	assertRowInt(t, ctx, pool, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'run_live_snapshot'
		  AND ((column_name = 'seq' AND data_type = 'bigint')
		    OR column_name IN ('changed_files', 'actor_id', 'reason', 'a0_invalidated'))`, 5)
	for _, tbl := range []string{"ctx_next.run_write_blob_snapshot", "ctx_next.run_live_snapshot"} {
		assertRowInt(t, ctx, pool, fmt.Sprintf(`
			SELECT count(*) FROM pg_trigger
			WHERE tgrelid = '%s'::regclass
			  AND tgname = 'immutable'
			  AND NOT tgisinternal`, tbl), 1)
	}

	// Verify backfill upgrade on a DB that already applied 061 before 060.
	backfillApp := migrateHistoricalDesk(t, 61, 60)
	assertRowInt(t, ctx, backfillApp.db, `SELECT (to_regclass('ctx_next.operator_hunk_note') IS NOT NULL)::int`, 1)
	assertRowInt(t, ctx, backfillApp.db, `SELECT (to_regclass('ctx_next.run_write_blob_snapshot') IS NULL)::int`, 1)
	_, bfTrace, err := migrationsFor(backfillApp).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(bfTrace, migration060Name) {
		t.Fatalf("backfill apply %s after 061: trace=%v err=%v", migration060Name, bfTrace, err)
	}
	assertRepeatMigrateNoop(t, ctx, backfillApp)
}

func TestRunSubcommitSnapshotsImmutableTriggers(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-060-imm-")
	if _, _, err := migrationsFor(&App{db: pool}).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	f := seedSnapshotTestFixture(t, ctx, pool)
	q := dbgen.New(pool)

	blob, err := q.RunWriteBlobSnapshotInsert(ctx, dbgen.RunWriteBlobSnapshotInsertParams{
		RunID:      f.runID,
		TaskID:     f.taskID,
		Part:       f.part,
		Repo:       f.repo,
		ToolCallID: "call-1",
		FilePath:   "a.go",
		NewBlobOid: strings.Repeat("1", 40),
	})
	if err != nil {
		t.Fatalf("insert blob snapshot: %v", err)
	}
	live, err := q.RunLiveSnapshotInsert(ctx, dbgen.RunLiveSnapshotInsertParams{
		RunID:       f.runID,
		TaskID:      f.taskID,
		Part:        f.part,
		Repo:        f.repo,
		BaseSha:     strings.Repeat("a", 40),
		TreeSha:     strings.Repeat("b", 40),
		FileBlobs:   json.RawMessage(`{"a.go":"` + strings.Repeat("1", 40) + `"}`),
		TriggerKind: "test_run",
	})
	if err != nil {
		t.Fatalf("insert live snapshot: %v", err)
	}

	for _, tc := range []struct {
		name string
		sql  string
		id   int64
	}{
		{"update blob", "UPDATE ctx_next.run_write_blob_snapshot SET file_path = 'tampered.go' WHERE id = $1", blob.ID},
		{"delete blob", "DELETE FROM ctx_next.run_write_blob_snapshot WHERE id = $1", blob.ID},
		{"update live", "UPDATE ctx_next.run_live_snapshot SET trigger_kind = 'pre_submit' WHERE id = $1", live.ID},
		{"delete live", "DELETE FROM ctx_next.run_live_snapshot WHERE id = $1", live.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, mutErr := pool.Exec(ctx, tc.sql, tc.id)
			if mutErr == nil || !strings.Contains(mutErr.Error(), "append only") {
				t.Fatalf("%s must be rejected by immutable trigger, got err=%v", tc.name, mutErr)
			}
		})
	}
}

func TestRunSubcommitSnapshotsConstraints(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-060-chk-")
	if _, _, err := migrationsFor(&App{db: pool}).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	f := seedSnapshotTestFixture(t, ctx, pool)
	q := dbgen.New(pool)
	oid40 := strings.Repeat("c", 40)
	oid64 := strings.Repeat("d", 64)

	assertWriteBlobConstraints(t, ctx, q, f, oid40, oid64)
	assertLiveSnapshotConstraints(t, ctx, q, f, oid40, oid64)
}

func assertWriteBlobConstraints(t *testing.T, ctx context.Context, q *dbgen.Queries, f snapshotTestFixture, oid40, oid64 string) {
	t.Helper()
	// SHA-256 (64-hex) OIDs and deletion record (prev set, new empty) are valid.
	if _, err := q.RunWriteBlobSnapshotInsert(ctx, dbgen.RunWriteBlobSnapshotInsertParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, Seq: 1,
		FilePath: "sha256.go", NewBlobOid: oid64, OriginKind: "blind_edit",
	}); err != nil {
		t.Fatalf("valid sha256 blob insert failed: %v", err)
	}
	if _, err := q.RunWriteBlobSnapshotInsert(ctx, dbgen.RunWriteBlobSnapshotInsertParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, Seq: 2,
		FilePath: "deleted.go", PrevBlobOid: oid40, NewBlobOid: "", OriginKind: "human_direct",
	}); err != nil {
		t.Fatalf("valid delete blob insert failed: %v", err)
	}

	badCases := []struct {
		name string
		arg  dbgen.RunWriteBlobSnapshotInsertParams
		code string
	}{
		{"duplicate_seq", dbgen.RunWriteBlobSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, Seq: 1, FilePath: "x.go", NewBlobOid: oid40}, "23505"},
		{"both_oids_empty", dbgen.RunWriteBlobSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, FilePath: "empty.go"}, "23514"},
		{"bad_new_oid", dbgen.RunWriteBlobSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, FilePath: "x.go", NewBlobOid: "not-a-sha"}, "23514"},
		{"bad_prev_oid", dbgen.RunWriteBlobSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, FilePath: "x.go", PrevBlobOid: "ZZZZ", NewBlobOid: oid40}, "23514"},
		{"bad_origin", dbgen.RunWriteBlobSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, FilePath: "x.go", NewBlobOid: oid40, OriginKind: "unknown_origin"}, "23514"},
		{"blank_file_path", dbgen.RunWriteBlobSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, FilePath: "   ", NewBlobOid: oid40}, "23514"},
		{"blank_repo", dbgen.RunWriteBlobSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: " ", FilePath: "x.go", NewBlobOid: oid40}, "23514"},
		{"missing_run_fk", dbgen.RunWriteBlobSnapshotInsertParams{RunID: 999999, TaskID: f.taskID, Part: f.part, Repo: f.repo, FilePath: "x.go", NewBlobOid: oid40}, "23503"},
	}
	for _, tc := range badCases {
		if _, err := q.RunWriteBlobSnapshotInsert(ctx, tc.arg); err == nil {
			t.Fatalf("write_blob case %s unexpectedly succeeded", tc.name)
		} else {
			assertSnapshotPGCode(t, err, tc.code)
		}
	}
}

func assertLiveSnapshotConstraints(t *testing.T, ctx context.Context, q *dbgen.Queries, f snapshotTestFixture, oid40, oid64 string) {
	t.Helper()
	triggers := []string{"test_run", "eval_check", "hold_enter", "hold_release", "operator_request", "pre_submit"}
	for i, tr := range triggers {
		tree := oid40
		if i == 0 {
			tree = oid64
		}
		if _, err := q.RunLiveSnapshotInsert(ctx, dbgen.RunLiveSnapshotInsertParams{
			RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo,
			TreeSha: tree, TriggerKind: tr, OriginKind: "agent_observed", ActorKind: "agent",
		}); err != nil {
			t.Fatalf("valid live trigger %s failed: %v", tr, err)
		}
	}

	badCases := []struct {
		name string
		arg  dbgen.RunLiveSnapshotInsertParams
		code string
	}{
		{"duplicate_seq", dbgen.RunLiveSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, Seq: 1, TreeSha: oid40, TriggerKind: "test_run"}, "23505"},
		{"bad_trigger", dbgen.RunLiveSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: oid40, TriggerKind: "every_edit"}, "23514"},
		{"bad_origin", dbgen.RunLiveSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: oid40, TriggerKind: "test_run", OriginKind: "magic"}, "23514"},
		{"bad_actor", dbgen.RunLiveSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: oid40, TriggerKind: "test_run", ActorKind: "bot"}, "23514"},
		{"empty_tree_sha", dbgen.RunLiveSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: "", TriggerKind: "test_run"}, "23514"},
		{"bad_base_sha", dbgen.RunLiveSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, BaseSha: "short", TreeSha: oid40, TriggerKind: "test_run"}, "23514"},
		{"bad_parent_tree", dbgen.RunLiveSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, ParentTreeSha: "short", TreeSha: oid40, TriggerKind: "test_run"}, "23514"},
		{"non_object_file_blobs", dbgen.RunLiveSnapshotInsertParams{RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: oid40, FileBlobs: json.RawMessage(`[]`), TriggerKind: "test_run"}, "23514"},
		{"missing_run_fk", dbgen.RunLiveSnapshotInsertParams{RunID: 999999, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: oid40, TriggerKind: "test_run"}, "23503"},
	}
	for _, tc := range badCases {
		if _, err := q.RunLiveSnapshotInsert(ctx, tc.arg); err == nil {
			t.Fatalf("live_snapshot case %s unexpectedly succeeded", tc.name)
		} else {
			assertSnapshotPGCode(t, err, tc.code)
		}
	}
}

func TestRunSubcommitSnapshotsQueriesAndChaining(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-060-q-")
	if _, _, err := migrationsFor(&App{db: pool}).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	f := seedSnapshotTestFixture(t, ctx, pool)
	q := dbgen.New(pool)

	meta, err := q.RunSnapshotGetRunMeta(ctx, f.runID)
	if err != nil || meta.TaskID != f.taskID || meta.Repo != f.repo || meta.Part != f.part || meta.EndedAt != nil {
		t.Fatalf("RunSnapshotGetRunMeta = (%+v, %v)", meta, err)
	}
	activeIDs, err := q.RunSnapshotListActiveRunIDsByRepo(ctx, f.repo)
	if err != nil || !slices.Equal(activeIDs, []int64{f.runID}) {
		t.Fatalf("RunSnapshotListActiveRunIDsByRepo = (%v, %v), want [%d]", activeIDs, err, f.runID)
	}

	assertWriteBlobQueries(t, ctx, q, f)
	assertLiveSnapshotQueries(t, ctx, q, f)
}

func assertWriteBlobQueries(t *testing.T, ctx context.Context, q *dbgen.Queries, f snapshotTestFixture) {
	t.Helper()
	b1 := strings.Repeat("1", 40)
	b2 := strings.Repeat("2", 40)
	b3 := strings.Repeat("3", 40)

	s1, err := q.RunWriteBlobSnapshotInsert(ctx, dbgen.RunWriteBlobSnapshotInsertParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo,
		ToolCallID: "tc-1", FilePath: "a.go", NewBlobOid: b1,
	})
	if err != nil || s1.Seq != 1 || s1.PrevBlobOid != "" || s1.OriginKind != "agent_observed" {
		t.Fatalf("blob s1 = (%+v, %v)", s1, err)
	}
	// Second edit on same file auto-chains prev_blob_oid from s1.NewBlobOid.
	s2, err := q.RunWriteBlobSnapshotInsert(ctx, dbgen.RunWriteBlobSnapshotInsertParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo,
		ToolCallID: "tc-2", FilePath: "a.go", NewBlobOid: b2, OriginKind: "blind_edit",
	})
	if err != nil || s2.Seq != 2 || s2.PrevBlobOid != b1 || s2.OriginKind != "blind_edit" {
		t.Fatalf("blob s2 = (%+v, %v)", s2, err)
	}
	// Different run/part row to verify task-level filtering.
	if _, err := q.RunWriteBlobSnapshotInsert(ctx, dbgen.RunWriteBlobSnapshotInsertParams{
		RunID: f.run2ID, TaskID: f.taskID, Part: "R3", Repo: f.repo,
		ToolCallID: "tc-r3", FilePath: "b.go", NewBlobOid: b3,
	}); err != nil {
		t.Fatalf("blob r3: %v", err)
	}

	byRun, err := q.RunWriteBlobSnapshotListByRun(ctx, dbgen.RunWriteBlobSnapshotListByRunParams{
		RunID: f.runID, AfterSeq: 1, FilePath: "a.go", LimitRows: 10,
	})
	if err != nil || len(byRun) != 1 || byRun[0].ID != s2.ID {
		t.Fatalf("RunWriteBlobSnapshotListByRun filtered = (%+v, %v)", byRun, err)
	}
	byTask, err := q.RunWriteBlobSnapshotListByTask(ctx, dbgen.RunWriteBlobSnapshotListByTaskParams{TaskID: f.taskID})
	if err != nil || len(byTask) != 3 {
		t.Fatalf("RunWriteBlobSnapshotListByTask all = (%d, %v), want 3", len(byTask), err)
	}
	byPart, err := q.RunWriteBlobSnapshotListByTask(ctx, dbgen.RunWriteBlobSnapshotListByTaskParams{TaskID: f.taskID, Part: "R3"})
	if err != nil || len(byPart) != 1 || byPart[0].FilePath != "b.go" {
		t.Fatalf("RunWriteBlobSnapshotListByTask R3 = (%+v, %v)", byPart, err)
	}
	latest, err := q.RunWriteBlobSnapshotGetLatestByFile(ctx, dbgen.RunWriteBlobSnapshotGetLatestByFileParams{RunID: f.runID, FilePath: "a.go"})
	if err != nil || latest.ID != s2.ID || latest.NewBlobOid != b2 {
		t.Fatalf("RunWriteBlobSnapshotGetLatestByFile = (%+v, %v)", latest, err)
	}
	cnt, err := q.RunWriteBlobSnapshotCountByRun(ctx, f.runID)
	if err != nil || cnt != 2 {
		t.Fatalf("RunWriteBlobSnapshotCountByRun = (%d, %v), want 2", cnt, err)
	}
}

func assertLiveSnapshotQueries(t *testing.T, ctx context.Context, q *dbgen.Queries, f snapshotTestFixture) {
	t.Helper()
	t1 := strings.Repeat("4", 40)
	t2 := strings.Repeat("5", 40)
	t3 := strings.Repeat("6", 40)

	l1, err := q.RunLiveSnapshotInsert(ctx, dbgen.RunLiveSnapshotInsertParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo,
		BaseSha: strings.Repeat("a", 40), TreeSha: t1, TriggerKind: "eval_check",
	})
	if err != nil || l1.Seq != 1 || l1.ParentTreeSha != "" || string(l1.FileBlobs) != "{}" || l1.OriginKind != "agent_observed" || l1.ActorKind != "agent" {
		t.Fatalf("live l1 = (%+v, %v)", l1, err)
	}
	// Second checkpoint auto-chains parent_tree_sha from l1.TreeSha.
	l2, err := q.RunLiveSnapshotInsert(ctx, dbgen.RunLiveSnapshotInsertParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo,
		BaseSha: strings.Repeat("a", 40), TreeSha: t2,
		FileBlobs:   json.RawMessage(`{"a.go":"` + strings.Repeat("2", 40) + `"}`),
		TriggerKind: "hold_release", OriginKind: "human_direct", ActorKind: "operator",
	})
	if err != nil || l2.Seq != 2 || l2.ParentTreeSha != t1 || l2.OriginKind != "human_direct" || l2.ActorKind != "operator" {
		t.Fatalf("live l2 = (%+v, %v)", l2, err)
	}
	if _, err := q.RunLiveSnapshotInsert(ctx, dbgen.RunLiveSnapshotInsertParams{
		RunID: f.run2ID, TaskID: f.taskID, Part: "R3", Repo: f.repo,
		TreeSha: t3, TriggerKind: "pre_submit", ActorKind: "system",
	}); err != nil {
		t.Fatalf("live r3: %v", err)
	}

	gotID, err := q.RunLiveSnapshotGetByID(ctx, l2.ID)
	if err != nil || gotID.TreeSha != t2 {
		t.Fatalf("RunLiveSnapshotGetByID = (%+v, %v)", gotID, err)
	}
	gotSeq, err := q.RunLiveSnapshotGetByRunSeq(ctx, dbgen.RunLiveSnapshotGetByRunSeqParams{RunID: f.runID, Seq: 1})
	if err != nil || gotSeq.ID != l1.ID {
		t.Fatalf("RunLiveSnapshotGetByRunSeq = (%+v, %v)", gotSeq, err)
	}
	latest, err := q.RunLiveSnapshotGetLatestByRun(ctx, f.runID)
	if err != nil || latest.ID != l2.ID {
		t.Fatalf("RunLiveSnapshotGetLatestByRun = (%+v, %v)", latest, err)
	}
	filtered, err := q.RunLiveSnapshotListByRun(ctx, dbgen.RunLiveSnapshotListByRunParams{
		RunID: f.runID, AfterSeq: 0, TriggerKind: "hold_release", LimitRows: 10,
	})
	if err != nil || len(filtered) != 1 || filtered[0].ID != l2.ID {
		t.Fatalf("RunLiveSnapshotListByRun filtered = (%+v, %v)", filtered, err)
	}
	byTask, err := q.RunLiveSnapshotListByTask(ctx, dbgen.RunLiveSnapshotListByTaskParams{TaskID: f.taskID})
	if err != nil || len(byTask) != 3 {
		t.Fatalf("RunLiveSnapshotListByTask all = (%d, %v), want 3", len(byTask), err)
	}
	cnt, err := q.RunLiveSnapshotCountByRun(ctx, f.runID)
	if err != nil || cnt != 2 {
		t.Fatalf("RunLiveSnapshotCountByRun = (%d, %v), want 2", cnt, err)
	}
}

func TestRunSubcommitSnapshotsConcurrentSequencing(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-060-conc-")
	if _, _, err := migrationsFor(&App{db: pool}).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	f := seedSnapshotTestFixture(t, ctx, pool)

	const workers = 6
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			hexChar := fmt.Sprintf("%x", idx+1)
			oid := strings.Repeat(hexChar, 40)
			err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				q := dbgen.New(tx)
				if _, err := q.RunSnapshotLockRun(ctx, f.runID); err != nil {
					return err
				}
				if _, err := q.RunWriteBlobSnapshotInsert(ctx, dbgen.RunWriteBlobSnapshotInsertParams{
					RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo,
					ToolCallID: fmt.Sprintf("call-%d", idx), FilePath: "shared.go", NewBlobOid: oid,
				}); err != nil {
					return err
				}
				_, err := q.RunLiveSnapshotInsert(ctx, dbgen.RunLiveSnapshotInsertParams{
					RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo,
					TreeSha: oid, TriggerKind: "test_run",
				})
				return err
			})
			if err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent snapshot insert failed: %v", err)
	}

	q := dbgen.New(pool)
	blobs, err := q.RunWriteBlobSnapshotListByRun(ctx, dbgen.RunWriteBlobSnapshotListByRunParams{RunID: f.runID})
	if err != nil || len(blobs) != workers {
		t.Fatalf("concurrent blobs = (%d, %v), want %d", len(blobs), err, workers)
	}
	lives, err := q.RunLiveSnapshotListByRun(ctx, dbgen.RunLiveSnapshotListByRunParams{RunID: f.runID})
	if err != nil || len(lives) != workers {
		t.Fatalf("concurrent lives = (%d, %v), want %d", len(lives), err, workers)
	}
	for i := range workers {
		wantSeq := int64(i + 1)
		if blobs[i].Seq != wantSeq || lives[i].Seq != wantSeq {
			t.Fatalf("seq mismatch at %d: blob=%d live=%d want=%d", i, blobs[i].Seq, lives[i].Seq, wantSeq)
		}
		if i > 0 {
			if blobs[i].PrevBlobOid != blobs[i-1].NewBlobOid {
				t.Fatalf("blob chain broken at %d: prev=%s want=%s", i, blobs[i].PrevBlobOid, blobs[i-1].NewBlobOid)
			}
			if lives[i].ParentTreeSha != lives[i-1].TreeSha {
				t.Fatalf("live tree chain broken at %d: parent=%s want=%s", i, lives[i].ParentTreeSha, lives[i-1].TreeSha)
			}
		}
	}
}

func TestRunSubcommitSnapshotsReconcile063FromLegacy062(t *testing.T) {
	ctx := t.Context()
	app := migrateHistoricalDesk(t, 61, 60)
	legacy062 := fstest.MapFS{
		extraMigrationsDir + "/062_run_hold.sql": {Data: []byte(`
			ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_active boolean NOT NULL DEFAULT false;
			CREATE TABLE IF NOT EXISTS run_live_snapshot (
				id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
				run_id bigint NOT NULL REFERENCES work_run(id), task_id uuid NOT NULL REFERENCES task(id),
				part text NOT NULL CHECK (btrim(part) <> ''), repo text NOT NULL DEFAULT '',
				seq integer NOT NULL CHECK (seq > 0),
				base_sha text NOT NULL DEFAULT '' CHECK (base_sha = '' OR base_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
				parent_tree_sha text NOT NULL DEFAULT '' CHECK (parent_tree_sha = '' OR parent_tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
				tree_sha text NOT NULL CHECK (tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
				file_blobs jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(file_blobs) = 'object'),
				changed_files jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(changed_files) = 'array'),
				trigger_kind text NOT NULL CHECK (trigger_kind IN ('test_run','eval_check','hold_enter','hold_release','operator_request','pre_submit')),
				origin_kind text NOT NULL CHECK (origin_kind IN ('agent_observed','human_direct','system')),
				actor_kind text NOT NULL CHECK (actor_kind IN ('agent','operator','system')),
				actor_id text NOT NULL DEFAULT '', reason text NOT NULL DEFAULT '',
				a0_invalidated boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
				UNIQUE (run_id, seq)
			);
			CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON run_live_snapshot FOR EACH ROW EXECUTE FUNCTION reject_edit();`)},
	}
	if _, err := pgops.ApplyExtraMigrationsFromFS(ctx, app.db, legacy062, extraMigrationsDir); err != nil {
		t.Fatalf("apply legacy 062: %v", err)
	}
	f := seedSnapshotTestFixture(t, ctx, app.db)
	q := dbgen.New(app.db)
	t1, t2 := strings.Repeat("1", 40), strings.Repeat("2", 40)
	if _, err := q.RunInsertLiveSnapshot(ctx, dbgen.RunInsertLiveSnapshotParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: t1,
		FileBlobs: json.RawMessage(`{"a.go":"` + t1 + `"}`), ChangedFiles: json.RawMessage(`["a.go"]`),
		TriggerKind: "hold_enter", OriginKind: "human_direct", ActorKind: "operator", ActorID: "op-1", Reason: "edit",
	}); err != nil {
		t.Fatalf("legacy 062 RunInsertLiveSnapshot: %v", err)
	}
	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(trace, migration060Name) || !slices.Contains(trace, migration063Name) {
		t.Fatalf("upgrade from legacy 062: trace=%v err=%v", trace, err)
	}
	assertRepeatMigrateNoop(t, ctx, app)
	assertTablesExist(t, ctx, app.db, "ctx_next.run_write_blob_snapshot", "ctx_next.idx_run_live_snapshot_repo_tree", "ctx_next.idx_run_live_snapshot_run_seq")
	assertRowInt(t, ctx, app.db, `SELECT (data_type = 'bigint')::int FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'run_live_snapshot' AND column_name = 'seq'`, 1)

	prev, err := q.RunLiveSnapshotGetByRunSeq(ctx, dbgen.RunLiveSnapshotGetByRunSeqParams{RunID: f.runID, Seq: 1})
	if err != nil || prev.ActorID != "op-1" || prev.Reason != "edit" || string(prev.ChangedFiles) != `["a.go"]` {
		t.Fatalf("reconciled row 1 = (%+v, %v)", prev, err)
	}
	next, err := q.RunLiveSnapshotInsert(ctx, dbgen.RunLiveSnapshotInsertParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: t2,
		TriggerKind: "test_run", OriginKind: "blind_edit", ActorKind: "worker",
	})
	if err != nil || next.Seq != 2 || next.ParentTreeSha != t1 || next.OriginKind != "blind_edit" || next.ActorKind != "worker" {
		t.Fatalf("reconciled row 2 = (%+v, %v)", next, err)
	}
}

func TestRunSubcommitSnapshotsReconcile063FromLegacy060(t *testing.T) {
	ctx := t.Context()
	app := migrateHistoricalDesk(t, 59)
	legacy060 := fstest.MapFS{
		extraMigrationsDir + "/" + migration060Name: {Data: []byte(`
			CREATE TABLE IF NOT EXISTS run_live_snapshot (
				id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
				run_id bigint NOT NULL REFERENCES work_run(id), task_id uuid NOT NULL REFERENCES task(id),
				part text NOT NULL CHECK (btrim(part) <> ''), repo text NOT NULL CHECK (btrim(repo) <> ''),
				seq bigint NOT NULL CHECK (seq > 0),
				base_sha text NOT NULL DEFAULT '' CHECK (base_sha = '' OR base_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
				parent_tree_sha text NOT NULL DEFAULT '' CHECK (parent_tree_sha = '' OR parent_tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
				tree_sha text NOT NULL CHECK (tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
				file_blobs jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(file_blobs) = 'object'),
				trigger_kind text NOT NULL CHECK (trigger_kind IN ('test_run','eval_check','hold_enter','hold_release','operator_request','pre_submit')),
				origin_kind text NOT NULL DEFAULT 'agent_observed' CHECK (origin_kind IN ('agent_observed','blind_edit','human_direct','unobserved_diff','not_observed')),
				actor_kind text NOT NULL DEFAULT 'agent' CHECK (actor_kind IN ('agent','worker','operator','system')),
				created_at timestamptz NOT NULL DEFAULT clock_timestamp(), UNIQUE (run_id, seq)
			);
			CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON run_live_snapshot FOR EACH ROW EXECUTE FUNCTION reject_edit();`)},
	}
	if _, err := pgops.ApplyExtraMigrationsFromFS(ctx, app.db, legacy060, extraMigrationsDir); err != nil {
		t.Fatalf("apply legacy 060: %v", err)
	}
	f := seedSnapshotTestFixture(t, ctx, app.db)
	t1, t2 := strings.Repeat("3", 40), strings.Repeat("4", 40)
	mustExec(t, ctx, app.db, `INSERT INTO ctx_next.run_live_snapshot(run_id, task_id, part, repo, seq, tree_sha, trigger_kind) VALUES ($1,$2,$3,$4,1,$5,'eval_check')`, f.runID, f.taskID, f.part, f.repo, t1)

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(trace, migration063Name) {
		t.Fatalf("upgrade from legacy 060: trace=%v err=%v", trace, err)
	}
	assertRepeatMigrateNoop(t, ctx, app)
	q := dbgen.New(app.db)
	holdID, err := q.RunInsertLiveSnapshot(ctx, dbgen.RunInsertLiveSnapshotParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: "", ParentTreeSha: t1, TreeSha: t2,
		FileBlobs: json.RawMessage(`{}`), ChangedFiles: json.RawMessage(`["b.go"]`),
		TriggerKind: "hold_release", OriginKind: "system", ActorKind: "operator", ActorID: "op-2", Reason: "done", A0Invalidated: true,
	})
	if err != nil {
		t.Fatalf("reconciled RunInsertLiveSnapshot: %v", err)
	}
	got, err := q.RunLiveSnapshotGetByID(ctx, holdID)
	if err != nil || got.Seq != 2 || got.Repo != "" || !got.A0Invalidated || got.ActorID != "op-2" || string(got.ChangedFiles) != `["b.go"]` {
		t.Fatalf("reconciled hold row = (%+v, %v)", got, err)
	}
	if _, err := q.RunInsertLiveSnapshot(ctx, dbgen.RunInsertLiveSnapshotParams{
		RunID: f.runID, TaskID: f.taskID, Part: f.part, Repo: f.repo, TreeSha: t2,
		FileBlobs: json.RawMessage(`{}`), ChangedFiles: json.RawMessage(`{}`),
		TriggerKind: "hold_enter", OriginKind: "system", ActorKind: "operator",
	}); err == nil {
		t.Fatal("non-array changed_files must violate CHECK")
	} else {
		assertSnapshotPGCode(t, err, "23514")
	}
}
