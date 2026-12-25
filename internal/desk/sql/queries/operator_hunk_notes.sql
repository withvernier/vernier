-- Queries for private operator hunk notes and team review threads (ADR-0062, ADR-0063).
-- All callers MUST enforce private = project-human-only ACL before executing.

-- name: InsertOperatorHunkNote :one
INSERT INTO operator_hunk_note (
    project_id,
    parent_note_id,
    task_id,
    part,
    request_id,
    live_snapshot_id,
    tree_sha,
    repo,
    file_path,
    blob_oid,
    hunk_header,
    hunk_fingerprint,
    line_key,
    author_id,
    body
) VALUES (
    sqlc.arg(project_id),
    sqlc.narg(parent_note_id),
    sqlc.arg(task_id),
    sqlc.arg(part),
    sqlc.narg(request_id),
    sqlc.narg(live_snapshot_id),
    sqlc.arg(tree_sha),
    sqlc.arg(repo),
    sqlc.arg(file_path),
    sqlc.arg(blob_oid),
    sqlc.arg(hunk_header),
    sqlc.arg(hunk_fingerprint),
    sqlc.arg(line_key),
    sqlc.arg(author_id),
    sqlc.arg(body)
)
RETURNING *;

-- name: GetOperatorHunkNote :one
SELECT *
FROM operator_hunk_note
WHERE id = sqlc.arg(id)
  AND project_id = sqlc.arg(project_id);

-- name: ListOperatorHunkNotesByTask :many
SELECT *
FROM operator_hunk_note
WHERE project_id = sqlc.arg(project_id)
  AND task_id = sqlc.arg(task_id)
  AND (sqlc.narg(part)::text IS NULL OR part = sqlc.narg(part)::text)
  AND (sqlc.narg(request_id)::bigint IS NULL OR request_id = sqlc.narg(request_id)::bigint)
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
ORDER BY created_at ASC, id ASC;

-- name: ListOperatorHunkNoteReplies :many
SELECT *
FROM operator_hunk_note
WHERE project_id = sqlc.arg(project_id)
  AND parent_note_id = sqlc.arg(parent_note_id)
ORDER BY created_at ASC, id ASC;

-- name: UpdateOperatorHunkNote :one
UPDATE operator_hunk_note
SET body = COALESCE(sqlc.narg(body)::text, body),
    status = COALESCE(sqlc.narg(status)::text, status),
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND project_id = sqlc.arg(project_id)
  AND status <> 'promoted'
  AND (sqlc.narg(status)::text IS NULL OR sqlc.narg(status)::text IN ('active', 'resolved'))
RETURNING *;

-- name: PromoteOperatorHunkNote :one
UPDATE operator_hunk_note
SET status = 'promoted',
    promoted_comment_id = sqlc.arg(promoted_comment_id),
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND project_id = sqlc.arg(project_id)
  AND status <> 'promoted'
RETURNING *;

-- name: DeleteOperatorHunkNote :execrows
DELETE FROM operator_hunk_note
WHERE id = sqlc.arg(id)
  AND project_id = sqlc.arg(project_id);

-- name: InsertPromotedReviewDiffComment :one
INSERT INTO review_diff_comment (
    request_id, file_path, line_number, line_key, commit_sha, body, author
) VALUES (
    sqlc.arg(request_id),
    sqlc.arg(file_path),
    sqlc.arg(line_number),
    sqlc.arg(line_key),
    sqlc.arg(commit_sha),
    sqlc.arg(body),
    sqlc.arg(author)
)
RETURNING id;

-- name: GetLatestPartGitSnapshot :one
SELECT r.id AS request_id, gs.repo, gs.base_sha, gs.base_tree_sha, gs.head_sha, gs.tree_sha, gs.file_blobs
FROM review_request r
JOIN review_request_git_snapshot gs ON gs.request_id = r.id
WHERE r.task_id = sqlc.arg(task_id)
  AND r.part = sqlc.arg(part)
  AND (sqlc.arg(repo)::text = '' OR gs.repo = sqlc.arg(repo)::text)
ORDER BY r.id DESC
LIMIT 1;
