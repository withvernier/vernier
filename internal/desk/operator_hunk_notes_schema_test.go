package desk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/dbgen"
)

type hunkNoteTestSeed struct {
	projectID string
	taskID    string
	otherTask string
	requestID int64
	repo      string
}

func acquireCtxNextConn(t *testing.T, ctx context.Context, pool *pgxpool.Pool) *pgxpool.Conn {
	t.Helper()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	t.Cleanup(conn.Release)
	if _, err := conn.Exec(ctx, "SET search_path TO ctx_next, public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	return conn
}

func seedOperatorHunkNoteFixture(t *testing.T, ctx context.Context, conn *pgxpool.Conn) hunkNoteTestSeed {
	t.Helper()
	const (
		projectID = "11111111-1111-4111-8111-111111111111"
		taskID    = "22222222-2222-4222-8222-222222222222"
		otherTask = "33333333-3333-4333-8333-333333333333"
		repo      = "local-hunk-notes-test"
		headSHA   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		treeSHA   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		blobOID   = "cccccccccccccccccccccccccccccccccccccccc"
	)
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'Primary task', 'local'), ($2, 'work', 'Other task', 'local')`, []any{taskID, otherTask}},
		{`INSERT INTO criterion (task_id, code, revision, meaning) VALUES ($1, 'C1', 1, 'Schema test criterion')`, []any{taskID}},
		{`INSERT INTO plan (task_id, rev, body_ref) VALUES ($1, 1, 'plan:1')`, []any{taskID}},
		{`INSERT INTO plan_part (task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', jsonb_build_object($2::text, 'main'))`, []any{taskID, repo}},
		{`INSERT INTO part_criterion (task_id, plan_rev, part, code, revision) VALUES ($1, 1, 'R1', 'C1', 1)`, []any{taskID}},
	} {
		if _, err := conn.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed %q: %v", stmt.sql, err)
		}
	}

	var planReqID int64
	if err := conn.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref)
		VALUES ($1, 1, NULL, 'local', 'agent', 'plan:1')
		RETURNING id
	`, taskID).Scan(&planReqID); err != nil {
		t.Fatalf("insert plan review_request: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO decision (request_id, actor_id, verdict, reason)
		VALUES ($1, 'local', 'approve', 'approved for schema test')
	`, planReqID); err != nil {
		t.Fatalf("approve plan: %v", err)
	}

	var reqID int64
	if err := conn.QueryRow(ctx, `
		INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
		VALUES ($1, 1, 'R1', 'local', 'agent', 'commit:' || $2, jsonb_build_object($3::text, $2::text))
		RETURNING id
	`, taskID, headSHA, repo).Scan(&reqID); err != nil {
		t.Fatalf("insert review_request: %v", err)
	}

	q := dbgen.New(conn)
	blobs, _ := json.Marshal(map[string]string{"internal/app.go": blobOID})
	if err := q.ReviewGitSnapshotInsert(ctx, dbgen.ReviewGitSnapshotInsertParams{
		RequestID:   reqID,
		Repo:        repo,
		BaseSha:     strings.Repeat("1", 40),
		BaseTreeSha: strings.Repeat("2", 40),
		HeadSha:     headSHA,
		TreeSha:     treeSHA,
		FileBlobs:   blobs,
	}); err != nil {
		t.Fatalf("insert review_request_git_snapshot: %v", err)
	}

	return hunkNoteTestSeed{
		projectID: projectID,
		taskID:    taskID,
		otherTask: otherTask,
		requestID: reqID,
		repo:      repo,
	}
}

func TestMigrations061OperatorHunkNotesSchemaAndIdempotency(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-061-")
	app := &App{db: pool}

	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(trace, "061_operator_hunk_notes.sql") {
		t.Fatalf("migrate 061 err=%v trace=%v", err, trace)
	}
	assertTablesExist(t, ctx, pool,
		"ctx_next.operator_hunk_note",
		"ctx_next.idx_operator_hunk_note_task_part_req",
		"ctx_next.idx_operator_hunk_note_parent",
		"ctx_next.idx_operator_hunk_note_repo_blob",
		"ctx_next.idx_operator_hunk_note_live_snapshot",
	)
	assertRepeatMigrateNoop(t, ctx, app)
}

func insertTestHunkNotePair(t *testing.T, ctx context.Context, q *dbgen.Queries, seed hunkNoteTestSeed) (dbgen.OperatorHunkNote, dbgen.OperatorHunkNote) {
	t.Helper()
	treeSHA := strings.Repeat("b", 40)
	blobOID := strings.Repeat("c", 40)
	hunkFP := strings.Repeat("d", 64)
	reqID := seed.requestID

	root, err := q.InsertOperatorHunkNote(ctx, dbgen.InsertOperatorHunkNoteParams{
		ProjectID: seed.projectID, TaskID: seed.taskID, Part: "R1", RequestID: &reqID,
		TreeSha: treeSHA, Repo: seed.repo, FilePath: "internal/app.go", BlobOid: blobOID,
		HunkHeader: "@@ -10,4 +10,7 @@", HunkFingerprint: hunkFP, LineKey: "internal/app.go:12",
		AuthorID: "local", Body: "Проверить граничный случай nil-контекста",
	})
	if err != nil {
		t.Fatalf("InsertOperatorHunkNote(root): %v", err)
	}
	if root.Status != "active" || root.PromotedCommentID != nil || root.ParentNoteID != nil {
		t.Fatalf("unexpected root note state: %+v", root)
	}

	parentID := root.ID
	reply, err := q.InsertOperatorHunkNote(ctx, dbgen.InsertOperatorHunkNoteParams{
		ProjectID: seed.projectID, ParentNoteID: &parentID, TaskID: seed.taskID, Part: "R1", RequestID: &reqID,
		TreeSha: treeSHA, Repo: seed.repo, FilePath: "internal/app.go", BlobOid: blobOID,
		HunkHeader: "@@ -10,4 +10,7 @@", HunkFingerprint: hunkFP, LineKey: "internal/app.go:12",
		AuthorID: "local", Body: "Согласен, добавим отдельное замечание на возврате",
	})
	if err != nil {
		t.Fatalf("InsertOperatorHunkNote(reply): %v", err)
	}
	if reply.ParentNoteID == nil || *reply.ParentNoteID != root.ID {
		t.Fatalf("unexpected reply parent_note_id: %+v", reply)
	}
	return root, reply
}

func TestOperatorHunkNotesCRUDTreePromoteAndCascade(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-hunk-notes-crud-")
	app := &App{db: pool}
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	conn := acquireCtxNextConn(t, ctx, pool)
	seed := seedOperatorHunkNoteFixture(t, ctx, conn)
	q := dbgen.New(conn)

	root, reply := insertTestHunkNotePair(t, ctx, q, seed)
	part, reqID, parentID := "R1", seed.requestID, root.ID

	all, err := q.ListOperatorHunkNotesByTask(ctx, dbgen.ListOperatorHunkNotesByTaskParams{
		ProjectID: seed.projectID, TaskID: seed.taskID, Part: &part, RequestID: &reqID,
	})
	if err != nil || len(all) != 2 || all[0].ID != root.ID || all[1].ID != reply.ID {
		t.Fatalf("ListOperatorHunkNotesByTask = %+v, err=%v", all, err)
	}
	replies, err := q.ListOperatorHunkNoteReplies(ctx, dbgen.ListOperatorHunkNoteRepliesParams{
		ProjectID: seed.projectID, ParentNoteID: &parentID,
	})
	if err != nil || len(replies) != 1 || replies[0].ID != reply.ID {
		t.Fatalf("ListOperatorHunkNoteReplies = %+v, err=%v", replies, err)
	}

	editedBody, resolvedStatus := "Уточнено: проверить nil-контекст и таймаут", "resolved"
	updated, err := q.UpdateOperatorHunkNote(ctx, dbgen.UpdateOperatorHunkNoteParams{
		ID: reply.ID, ProjectID: seed.projectID, Body: &editedBody, Status: &resolvedStatus,
	})
	if err != nil || updated.Body != editedBody || updated.Status != "resolved" {
		t.Fatalf("UpdateOperatorHunkNote = %+v, err=%v", updated, err)
	}

	commentID, err := q.InsertPromotedReviewDiffComment(ctx, dbgen.InsertPromotedReviewDiffCommentParams{
		RequestID: reqID, FilePath: "internal/app.go", LineNumber: 12, LineKey: "internal/app.go:12",
		CommitSha: strings.Repeat("a", 40), Body: updated.Body, Author: "Local Operator",
	})
	if err != nil || commentID <= 0 {
		t.Fatalf("InsertPromotedReviewDiffComment = %d, err=%v", commentID, err)
	}
	promoted, err := q.PromoteOperatorHunkNote(ctx, dbgen.PromoteOperatorHunkNoteParams{
		ID: reply.ID, ProjectID: seed.projectID, PromotedCommentID: &commentID,
	})
	if err != nil || promoted.Status != "promoted" || promoted.PromotedCommentID == nil || *promoted.PromotedCommentID != commentID {
		t.Fatalf("PromoteOperatorHunkNote = %+v, err=%v", promoted, err)
	}

	activeStatus := "active"
	if _, err := q.UpdateOperatorHunkNote(ctx, dbgen.UpdateOperatorHunkNoteParams{
		ID: reply.ID, ProjectID: seed.projectID, Status: &activeStatus,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected pgx.ErrNoRows updating promoted note, got %v", err)
	}

	snap, err := q.GetLatestPartGitSnapshot(ctx, dbgen.GetLatestPartGitSnapshotParams{
		TaskID: seed.taskID, Part: &part, Repo: seed.repo,
	})
	if err != nil || snap.RequestID != reqID || snap.TreeSha != strings.Repeat("b", 40) {
		t.Fatalf("GetLatestPartGitSnapshot = %+v, err=%v", snap, err)
	}

	deleted, err := q.DeleteOperatorHunkNote(ctx, dbgen.DeleteOperatorHunkNoteParams{ID: root.ID, ProjectID: seed.projectID})
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteOperatorHunkNote(root) = %d, err=%v", deleted, err)
	}
	if _, err := q.GetOperatorHunkNote(ctx, dbgen.GetOperatorHunkNoteParams{ID: reply.ID, ProjectID: seed.projectID}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected cascade delete of child reply, got err=%v", err)
	}
	var comments int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM review_diff_comment").Scan(&comments); err != nil || comments != 1 {
		t.Fatalf("expected 1 preserved review_diff_comment, got %d err=%v", comments, err)
	}
}

func TestOperatorHunkNotesSchemaCheckAndIsolationConstraints(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-hunk-notes-checks-")
	app := &App{db: pool}
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	conn := acquireCtxNextConn(t, ctx, pool)
	seed := seedOperatorHunkNoteFixture(t, ctx, conn)
	q := dbgen.New(conn)

	root, err := q.InsertOperatorHunkNote(ctx, dbgen.InsertOperatorHunkNoteParams{
		ProjectID: seed.projectID,
		TaskID:    seed.taskID,
		Part:      "R1",
		Repo:      seed.repo,
		FilePath:  "internal/app.go",
		AuthorID:  "local",
		Body:      "Базовая заметка",
	})
	if err != nil {
		t.Fatalf("insert root: %v", err)
	}

	badParent := root.ID
	cases := []struct {
		name   string
		params dbgen.InsertOperatorHunkNoteParams
	}{
		{
			name: "cross-task parent rejected",
			params: dbgen.InsertOperatorHunkNoteParams{
				ProjectID: seed.projectID, ParentNoteID: &badParent, TaskID: seed.otherTask,
				Part: "R1", Repo: seed.repo, FilePath: "internal/app.go", AuthorID: "local", Body: "cross task",
			},
		},
		{
			name: "cross-project parent rejected",
			params: dbgen.InsertOperatorHunkNoteParams{
				ProjectID: "99999999-9999-4999-8999-999999999999", ParentNoteID: &badParent, TaskID: seed.taskID,
				Part: "R1", Repo: seed.repo, FilePath: "internal/app.go", AuthorID: "local", Body: "cross project",
			},
		},
		{
			name: "invalid blob oid rejected",
			params: dbgen.InsertOperatorHunkNoteParams{
				ProjectID: seed.projectID, TaskID: seed.taskID, Part: "R1",
				Repo: seed.repo, FilePath: "internal/app.go", BlobOid: "not-a-sha", AuthorID: "local", Body: "bad blob",
			},
		},
		{
			name: "invalid hunk fingerprint rejected",
			params: dbgen.InsertOperatorHunkNoteParams{
				ProjectID: seed.projectID, TaskID: seed.taskID, Part: "R1",
				Repo: seed.repo, FilePath: "internal/app.go", HunkFingerprint: "abcd", AuthorID: "local", Body: "bad fp",
			},
		},
		{
			name: "blank body rejected",
			params: dbgen.InsertOperatorHunkNoteParams{
				ProjectID: seed.projectID, TaskID: seed.taskID, Part: "R1",
				Repo: seed.repo, FilePath: "internal/app.go", AuthorID: "local", Body: "   ",
			},
		},
		{
			name: "unknown author rejected",
			params: dbgen.InsertOperatorHunkNoteParams{
				ProjectID: seed.projectID, TaskID: seed.taskID, Part: "R1",
				Repo: seed.repo, FilePath: "internal/app.go", AuthorID: "ghost-actor", Body: "bad author",
			},
		},
	}

	for _, tc := range cases {
		if _, err := q.InsertOperatorHunkNote(ctx, tc.params); err == nil {
			t.Errorf("%s: expected constraint error, got nil", tc.name)
		}
	}

	if _, err := conn.Exec(ctx, `UPDATE operator_hunk_note SET status = 'promoted' WHERE id = $1`, root.ID); err == nil {
		t.Fatal("expected CHECK violation when setting status='promoted' without promoted_comment_id")
	}
}
