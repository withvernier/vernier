-- Queries from internal/desk/work_submit.go (lifecycle, provenance, message receive)

-- name: SubmitCancelPendingHandoffs :exec
UPDATE run_handoff
SET status = 'cancelled', resolved_at = clock_timestamp()
WHERE task_id = $1 AND status = 'pending';

-- name: SubmitSupersedeActiveRuns :exec
UPDATE work_run
SET ended_at = clock_timestamp(), outcome = 'superseded'
WHERE task_id = $1 AND ended_at IS NULL;

-- name: SubmitGetInboxTaskID :one
SELECT task_id::text AS task_id
FROM inbox
WHERE id = $1;

-- name: SubmitInsertMessageProvenance :exec
INSERT INTO message_provenance (
    message_id, channel, sender_kind, ingress_principal_id, author_principal_id,
    integrity, confidentiality, sanitized_blob_sha256, original_sha256,
    audit_findings, suggested_task_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11);

-- name: SubmitGetReplyParent :one
SELECT m.thread_key,
       COALESCE(mt.task_id::text, '')::text AS task_id,
       l.private,
       COALESCE(lc.part, '')::text AS part,
       (lc.letter_id IS NOT NULL)::boolean AS has_parent_criterion,
       COALESCE(mp.confidentiality, 'public')::text AS confidentiality
FROM letter l
JOIN message m ON m.id = l.id
LEFT JOIN message_task mt ON mt.message_id = l.id
LEFT JOIN letter_criterion lc ON lc.letter_id = l.id
LEFT JOIN message_provenance mp ON mp.message_id = l.id
WHERE l.id = $1;

-- name: SubmitGetTaskIDByNumber :one
SELECT task_id::text AS task_id
FROM item
WHERE number = $1;

-- name: SubmitGetCurrentPartCriterion :one
SELECT p.plan_rev, pc.code, pc.revision, p.request_id
FROM current_plan p
JOIN part_criterion pc ON pc.task_id = p.task_id AND pc.plan_rev = p.plan_rev
WHERE p.task_id = $1
  AND pc.part = $2
  AND pc.code = pc.part;

-- name: SubmitInsertMessage :one
INSERT INTO message (account, thread_key, external_id)
VALUES (
    sqlc.arg(account)::text,
    COALESCE(NULLIF(sqlc.arg(thread_key)::text, ''), gen_random_uuid()::text),
    COALESCE(NULLIF(sqlc.arg(external_id)::text, ''), gen_random_uuid()::text)
)
RETURNING id;

-- name: SubmitInsertMessageTask :exec
INSERT INTO message_task (message_id, task_id)
VALUES ($1, $2);

-- name: SubmitInsertLetter :exec
INSERT INTO letter (id, sender, title, body, private, status)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: SubmitInsertReply :exec
INSERT INTO reply (letter_id, parent_id)
VALUES ($1, $2);
