-- name: InsertAttributedMessageProvenance :exec
INSERT INTO message_provenance (
    message_id, channel, sender_kind, ingress_principal_id, author_principal_id,
    integrity, confidentiality, sanitized_blob_sha256, original_sha256,
    audit_findings, suggested_task_id, authorship
) VALUES (
    sqlc.arg(message_id), sqlc.arg(channel), sqlc.arg(sender_kind),
    sqlc.narg(ingress_principal_id), sqlc.narg(author_principal_id),
    sqlc.arg(integrity), sqlc.arg(confidentiality), sqlc.narg(sanitized_blob_sha256),
    sqlc.narg(original_sha256), sqlc.arg(audit_findings)::jsonb,
    sqlc.narg(suggested_task_id), sqlc.arg(authorship)
);

-- name: GetMessageAuthorship :one
SELECT authorship FROM message_provenance WHERE message_id = $1;

-- name: EnqueueTaskAttention :one
INSERT INTO task_attention (
    project_id, task_id, source_letter_id, source_actor_id, source_authorship,
    source_role, source_credential_ref, plan_rev, part_key, criterion_rev
)
SELECT p.project_id, t.id, l.id, sqlc.arg(source_actor_id), mp.authorship,
       sqlc.arg(source_role), sqlc.narg(source_credential_ref),
       COALESCE(lc.plan_rev, cp.plan_rev), lc.part, lc.criterion_rev
FROM desk_project p
JOIN task t ON t.id = sqlc.arg(task_id) AND t.kind = 'work'
JOIN message_task mt ON mt.task_id = t.id AND mt.message_id = sqlc.arg(source_letter_id)
JOIN letter l ON l.id = mt.message_id AND NOT l.private
JOIN message_provenance mp ON mp.message_id = l.id AND mp.authorship = 'human_direct'
    AND mp.integrity = 'trusted' AND mp.confidentiality = 'public'
LEFT JOIN letter_criterion lc ON lc.letter_id = l.id
LEFT JOIN current_plan cp ON cp.task_id = t.id
WHERE p.project_id = sqlc.arg(project_id)
  AND (SELECT count(*) FROM desk_project) = 1
-- Return the stored snapshot even when another transaction inserted it first.
ON CONFLICT (project_id, task_id, source_letter_id) DO UPDATE
SET source_letter_id = EXCLUDED.source_letter_id
RETURNING task_attention.*;

-- name: ListTaskAttention :many
SELECT * FROM task_attention
WHERE project_id = $1 AND task_id = $2
ORDER BY source_letter_id;

-- name: ClaimTaskAttention :one
WITH candidate AS (
    SELECT id FROM task_attention
    WHERE task_attention.project_id = sqlc.arg(project_id)
      AND status IN ('pending', 'deferred') AND available_at <= statement_timestamp()
    ORDER BY available_at, id
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE task_attention AS a
SET status = 'claimed',
    attempt_count = attempt_count + 1,
    claim_token = gen_random_uuid(),
    claim_until = clock_timestamp() + make_interval(secs => sqlc.arg(lease_seconds)::integer)
FROM candidate
WHERE a.id = candidate.id AND sqlc.arg(lease_seconds)::integer > 0
RETURNING a.*;

-- name: UpdateTaskAttentionStatus :one
UPDATE task_attention
SET status = sqlc.arg(next_status)::text,
    available_at = COALESCE(sqlc.narg(next_available_at)::timestamptz, available_at),
    claim_token = CASE WHEN sqlc.arg(next_status)::text = 'routing' THEN claim_token END,
    claim_until = CASE WHEN sqlc.arg(next_status)::text = 'routing' THEN claim_until END,
    assigned_run_id = sqlc.narg(assigned_run_id),
    chief_turn_id = sqlc.narg(chief_turn_id),
    action_card_id = sqlc.narg(action_card_id),
    outcome_kind = sqlc.narg(outcome_kind),
    outcome_ref = sqlc.narg(outcome_ref),
    completed_at = CASE WHEN sqlc.arg(next_status)::text IN ('replied', 'completed', 'escalated', 'superseded')
                        THEN clock_timestamp() END
WHERE task_attention.project_id = sqlc.arg(project_id) AND id = sqlc.arg(id)
  AND status = sqlc.arg(expected_status)::text
  AND claim_token = sqlc.arg(claim_token)::uuid AND claim_until > clock_timestamp()
  AND (
      (status = 'claimed' AND sqlc.arg(next_status)::text IN ('routing', 'deferred'))
      OR
      (status = 'routing' AND sqlc.arg(next_status)::text IN (
          'waiting_worker', 'waiting_approval', 'deferred', 'replied', 'completed', 'escalated'
      ))
  )
RETURNING *;

-- name: ReleaseExpiredTaskAttentionClaims :execrows
WITH expired AS (
    SELECT id FROM task_attention
    WHERE task_attention.project_id = sqlc.arg(project_id)
      AND status IN ('claimed', 'routing') AND claim_until <= statement_timestamp()
    FOR UPDATE SKIP LOCKED
)
UPDATE task_attention AS a
SET status = 'pending', available_at = clock_timestamp(), claim_token = NULL, claim_until = NULL
FROM expired
WHERE a.id = expired.id;
