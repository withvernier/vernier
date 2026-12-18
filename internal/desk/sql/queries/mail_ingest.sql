-- Queries from internal/desk/work_submit.go (letter criteria & resolve), ingest.go, and import.go

-- name: SubmitCopyLetterCriterionFromParent :exec
INSERT INTO letter_criterion (letter_id, task_id, plan_rev, part, code, criterion_rev, plan_request_id)
SELECT sqlc.arg(letter_id)::bigint, task_id, plan_rev, part, code, criterion_rev, plan_request_id
FROM letter_criterion
WHERE letter_id = sqlc.arg(parent_letter_id)::bigint;

-- name: SubmitInsertLetterCriterion :exec
INSERT INTO letter_criterion (letter_id, task_id, plan_rev, part, code, criterion_rev, plan_request_id)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: SubmitLockPendingLetter :one
SELECT title, private
FROM letter
WHERE id = $1 AND status = 'pending'
FOR UPDATE;

-- name: SubmitLinkThreadToTask :exec
INSERT INTO message_task (message_id, task_id)
SELECT m.id, sqlc.arg(task_id)::uuid
FROM message m
JOIN message root ON m.thread_key = root.thread_key
WHERE root.id = sqlc.arg(root_message_id)::bigint
ON CONFLICT DO NOTHING;

-- name: SubmitUpdateLetterStatus :exec
UPDATE letter
SET status = $1
WHERE id = $2;

-- name: SubmitUpdateGitOOBCommitStatus :exec
UPDATE git_oob_commit
SET status = $1, linked_task_id = $2
WHERE letter_id = $3;

-- name: IngestFindExistingMessage :one
SELECT l.id,
       l.status,
       mp.integrity,
       mp.confidentiality,
       mp.suggested_task_id,
       mp.sanitized_blob_sha256,
       mp.original_sha256
FROM message m
JOIN letter l ON l.id = m.id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE m.account = $1 AND m.external_id = $2;

-- name: IngestFindParentMessageByExternalID :one
SELECT id
FROM message
WHERE account = $1
  AND (external_id = $2 OR external_id LIKE $3)
ORDER BY id DESC
LIMIT 1;

-- name: IngestInsertSanitizedBlob :exec
INSERT INTO desk_blobs (sha256, media_type, size_bytes, data)
VALUES ($1, 'text/plain; charset=utf-8', $2, $3)
ON CONFLICT (sha256) DO NOTHING;

-- name: IngestGetMessageSuggestedTaskID :one
SELECT suggested_task_id
FROM message_provenance
WHERE message_id = $1;

-- name: ImportListAccountMessages :many
SELECT external_id, id
FROM message
WHERE account = $1;
