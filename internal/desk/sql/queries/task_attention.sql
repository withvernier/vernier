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

-- name: ListPublicTaskAttention :many
SELECT a.id, a.source_letter_id, a.status, a.assigned_run_id,
       COALESCE(a.outcome_kind, '')::text AS outcome_kind,
       a.created_at, a.completed_at
FROM task_attention a
JOIN message_task mt ON mt.task_id = a.task_id AND mt.message_id = a.source_letter_id
JOIN letter l ON l.id = mt.message_id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE a.project_id = sqlc.arg(project_id) AND a.task_id = sqlc.arg(task_id)
  AND (sqlc.arg(run_id)::bigint = 0 OR a.assigned_run_id = sqlc.arg(run_id)::bigint)
  AND (sqlc.arg(status_filter)::text = '' OR a.status = sqlc.arg(status_filter)::text)
  AND NOT l.private AND mp.confidentiality = 'public'
  AND mp.integrity = 'trusted' AND mp.authorship = 'human_direct'
ORDER BY a.created_at, a.id;

-- name: LockAttentionTaskNoKeyUpdateSkipLocked :one
SELECT i.number, i.task_rev
FROM item i
JOIN task t ON t.id = i.task_id
WHERE t.id = $1
FOR NO KEY UPDATE OF t, i SKIP LOCKED;

-- name: ListAttentionSources :many
SELECT a.source_letter_id,
       (CASE WHEN sqlc.arg(include_text)::boolean THEN left(l.title, 4096) ELSE '' END)::text AS title,
       (CASE WHEN sqlc.arg(include_text)::boolean THEN left(l.body, 4096) ELSE '' END)::text AS body,
       (sqlc.arg(include_text)::boolean AND (length(l.title) > 4096 OR length(l.body) > 4096))::boolean AS truncated
FROM task_attention a
JOIN letter l ON l.id = a.source_letter_id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE a.project_id = sqlc.arg(project_id)
  AND a.task_id = sqlc.arg(task_id)
  AND a.id = ANY(sqlc.arg(ids)::bigint[])
  AND a.source_credential_ref IS NULL
  AND (
      (a.source_actor_id = 'local' AND a.source_role = 'admin' AND mp.author_principal_id = 'operator:session')
      OR EXISTS (
          SELECT FROM project_member pm JOIN actor ac ON ac.id = pm.actor_id
          WHERE pm.project_id = a.project_id::text AND pm.actor_id = a.source_actor_id
            AND pm.role IN ('admin', 'maintainer', 'member')
            AND ac.kind = 'human' AND ac.disabled_at IS NULL
          FOR SHARE OF pm, ac
      )
  )
  AND NOT l.private AND mp.confidentiality = 'public'
  AND mp.integrity = 'trusted' AND mp.authorship = 'human_direct'
ORDER BY a.id
FOR SHARE OF l, mp;

-- name: FindAttentionWorkers :many
SELECT r.id
FROM work_run r
JOIN task t ON t.id = r.task_id
JOIN current_plan p ON p.task_id = r.task_id AND p.plan_rev = r.plan_rev
JOIN current_part cp ON (cp.task_id, cp.plan_rev, cp.part) = (r.task_id, r.plan_rev, r.part)
WHERE r.task_id = sqlc.arg(task_id)
  AND t.closed_status IS NULL
  AND p.verdict = 'approve'
  AND cp.state IN ('missing', 'stale', 'resubmit', 'returned')
  AND r.ended_at IS NULL
  AND btrim(r.holder) <> ''
  AND NOT r.tainted
  AND r.session_mode IN ('standard', 'wave_worker')
  AND NOT EXISTS (
      SELECT FROM task_attention a
      WHERE a.project_id = sqlc.arg(project_id)
        AND a.id = ANY(sqlc.arg(ids)::bigint[])
        AND ((a.plan_rev IS NOT NULL AND a.plan_rev <> r.plan_rev)
             OR (a.part_key IS NOT NULL AND a.part_key <> r.part))
  )
ORDER BY r.id
LIMIT 2
FOR SHARE OF r;

-- name: LockReadyAttentionTask :one
WITH pending AS (
    SELECT ta.id, ta.task_id, ta.created_at,
        min(ta.created_at) OVER w AS first_at,
        lag(ta.created_at) OVER w AS prev_at
    FROM task_attention ta
    WHERE ta.project_id = sqlc.arg(project_id)
      AND (sqlc.narg(task_id)::uuid IS NULL OR ta.task_id = sqlc.narg(task_id)::uuid)
      AND ta.status = 'pending' AND ta.available_at <= statement_timestamp()
    WINDOW w AS (PARTITION BY ta.task_id ORDER BY ta.created_at, ta.id)
), windows AS (
    SELECT *, min(created_at) FILTER (WHERE created_at >= prev_at + interval '2 seconds')
        OVER (PARTITION BY task_id) AS next_window_at
    FROM pending
), groups AS (
    SELECT task_id, array_agg(id ORDER BY created_at, id) AS ids,
        least(max(created_at) + interval '2 seconds', min(first_at) + interval '10 seconds') AS due_at
    FROM windows
    WHERE created_at < first_at + interval '10 seconds'
      AND (next_window_at IS NULL OR created_at < next_window_at)
    GROUP BY task_id
    UNION ALL
    SELECT ta.task_id, ARRAY[ta.id], ta.available_at
    FROM task_attention ta
    WHERE ta.project_id = sqlc.arg(project_id)
      AND (sqlc.narg(task_id)::uuid IS NULL OR ta.task_id = sqlc.narg(task_id)::uuid)
      AND ta.status = 'deferred'
    UNION ALL
    SELECT ta.task_id, array_agg(ta.id ORDER BY ta.created_at, ta.id), max(ta.claim_until)
    FROM task_attention ta
    WHERE ta.project_id = sqlc.arg(project_id)
      AND (sqlc.narg(task_id)::uuid IS NULL OR ta.task_id = sqlc.narg(task_id)::uuid)
      AND ta.status IN ('claimed', 'routing')
    GROUP BY ta.task_id, ta.claim_token
), ready AS (
    SELECT g.*
    FROM groups g
    WHERE g.due_at <= statement_timestamp()
      AND NOT EXISTS (
          SELECT FROM task_attention a
          WHERE a.project_id = sqlc.arg(project_id)
            AND a.task_id = g.task_id
            AND a.status IN ('claimed', 'routing')
            AND a.claim_until > statement_timestamp()
      )
)
SELECT t.id
FROM ready r JOIN task t ON t.id = r.task_id
ORDER BY r.due_at, r.ids[1]
LIMIT 1
FOR NO KEY UPDATE OF t SKIP LOCKED;

-- name: ClaimReadyAttentionGroup :many
WITH pending AS (
    SELECT ta.id, ta.task_id, ta.created_at,
        min(ta.created_at) OVER w AS first_at,
        lag(ta.created_at) OVER w AS prev_at
    FROM task_attention ta
    WHERE ta.project_id = sqlc.arg(project_id)
      AND (sqlc.narg(task_id)::uuid IS NULL OR ta.task_id = sqlc.narg(task_id)::uuid)
      AND ta.status = 'pending' AND ta.available_at <= statement_timestamp()
    WINDOW w AS (PARTITION BY ta.task_id ORDER BY ta.created_at, ta.id)
), windows AS (
    SELECT *, min(created_at) FILTER (WHERE created_at >= prev_at + interval '2 seconds')
        OVER (PARTITION BY task_id) AS next_window_at
    FROM pending
), groups AS (
    SELECT task_id, array_agg(id ORDER BY created_at, id) AS ids,
        least(max(created_at) + interval '2 seconds', min(first_at) + interval '10 seconds') AS due_at
    FROM windows
    WHERE created_at < first_at + interval '10 seconds'
      AND (next_window_at IS NULL OR created_at < next_window_at)
    GROUP BY task_id
    UNION ALL
    SELECT ta.task_id, ARRAY[ta.id], ta.available_at
    FROM task_attention ta
    WHERE ta.project_id = sqlc.arg(project_id)
      AND (sqlc.narg(task_id)::uuid IS NULL OR ta.task_id = sqlc.narg(task_id)::uuid)
      AND ta.status = 'deferred'
    UNION ALL
    SELECT ta.task_id, array_agg(ta.id ORDER BY ta.created_at, ta.id), max(ta.claim_until)
    FROM task_attention ta
    WHERE ta.project_id = sqlc.arg(project_id)
      AND (sqlc.narg(task_id)::uuid IS NULL OR ta.task_id = sqlc.narg(task_id)::uuid)
      AND ta.status IN ('claimed', 'routing')
    GROUP BY ta.task_id, ta.claim_token
), ready AS (
    SELECT g.*
    FROM groups g
    WHERE g.due_at <= statement_timestamp()
      AND NOT EXISTS (
          SELECT FROM task_attention a
          WHERE a.project_id = sqlc.arg(project_id)
            AND a.task_id = g.task_id
            AND a.status IN ('claimed', 'routing')
            AND a.claim_until > statement_timestamp()
      )
), chosen AS (
    SELECT ids FROM ready ORDER BY due_at, ids[1] LIMIT 1
), locked AS (
    SELECT a.id
    FROM task_attention a JOIN chosen c ON a.id = ANY(c.ids)
    FOR UPDATE OF a SKIP LOCKED
), lease AS (
    SELECT gen_random_uuid() AS token, clock_timestamp() + make_interval(secs => sqlc.arg(lease_seconds)::integer) AS deadline
)
UPDATE task_attention a
SET status = 'claimed',
    claim_token = lease.token,
    claim_until = lease.deadline,
    attempt_count = a.attempt_count + 1
FROM chosen, lease
WHERE a.id = ANY(chosen.ids)
  AND cardinality(chosen.ids) = (SELECT count(*) FROM locked)
RETURNING a.id, a.claim_token::text AS claim_token;

-- name: ListAttentionEscalationLetters :many
SELECT a.source_letter_id
FROM task_attention a
JOIN letter l ON l.id = a.source_letter_id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE a.project_id = sqlc.arg(project_id)
  AND a.id = ANY(sqlc.arg(ids)::bigint[])
  AND NOT l.private AND mp.confidentiality = 'public'
  AND mp.integrity = 'trusted' AND mp.authorship = 'human_direct'
ORDER BY a.created_at, a.id
FOR SHARE OF l, mp;

-- name: InsertAttentionServiceTurn :one
WITH session AS (
    INSERT INTO coordinator_session (project_key, profile_id, status)
    VALUES ($1, 'task_attention', 'closed')
    RETURNING id
)
INSERT INTO coordinator_turn (session_id, trigger_batch_id, trigger_kinds, trigger_rev, input_digest, status, ended_at)
SELECT id, $2, '["task_attention"]', $3, $4, 'cancelled', clock_timestamp()
FROM session
RETURNING id;

-- name: LockAttentionForDeliveryFailure :one
SELECT r.plan_rev, r.part
FROM task_attention a
JOIN work_run r ON (r.id, r.task_id) = (a.assigned_run_id, a.task_id)
WHERE a.project_id = sqlc.arg(project_id)
  AND a.task_id = sqlc.arg(task_id)
  AND a.id = sqlc.arg(id)
  AND a.status = 'waiting_worker'
  AND a.assigned_run_id = sqlc.arg(assigned_run_id)
  AND a.attempt_count = sqlc.arg(attempt_count)
  AND a.attempt_count > 0
  AND (sqlc.arg(reason)::text <> 'worker_stopped' OR r.ended_at IS NOT NULL)
FOR UPDATE OF a FOR SHARE OF r;

-- name: DeferTaskAttentionDelivery :exec
UPDATE task_attention
SET status = 'deferred',
    outcome_kind = sqlc.arg(outcome_kind),
    available_at = statement_timestamp() + sqlc.arg(delay_seconds)::bigint * interval '1 second',
    assigned_run_id = NULL
WHERE id = sqlc.arg(id);

-- name: LockAttentionForRetryResolve :one
SELECT a.status, a.action_card_id, r.id AS run_id, a.attempt_count, r.plan_rev, r.part
FROM task_attention a
JOIN work_run r ON (r.id, r.task_id) = (a.assigned_run_id, a.task_id)
WHERE a.project_id = $1 AND a.task_id = $2 AND a.id = $3
  AND a.outcome_kind IN ('retry_approval', 'retry_grant')
FOR UPDATE OF a;

-- name: GetAttentionRetryGrantByCard :one
SELECT id
FROM attention_retry_grant
WHERE action_card_id = $1;

-- name: LockAttentionEscalationCard :one
SELECT proposed_action,
       status,
       decided_by,
       COALESCE(expires_at > clock_timestamp(), false)::boolean AS card_live
FROM coordinator_action_card
WHERE id = $1 AND kind = $2 AND confidentiality = 'private'
FOR UPDATE;

-- name: LockAttentionRetryTask :one
SELECT i.number, i.task_rev
FROM item i
JOIN task t ON t.id = i.task_id
WHERE t.id = $1
FOR NO KEY UPDATE OF t, i;

-- name: CheckAttentionRetryRun :one
SELECT r.id
FROM work_run r
JOIN task t ON t.id = r.task_id
JOIN current_plan p ON (p.task_id, p.plan_rev) = (r.task_id, r.plan_rev)
JOIN current_part cp ON (cp.task_id, cp.plan_rev, cp.part) = (r.task_id, r.plan_rev, r.part)
WHERE r.id = $1
  AND (r.task_id, r.plan_rev, r.part) = ($2, $3, $4)
  AND r.ended_at IS NOT NULL
  AND r.outcome = 'stopped'
  AND NOT r.tainted
  AND r.parent_run_id IS NULL
  AND r.session_mode IN ('standard', 'wave_worker')
  AND t.closed_status IS NULL
  AND p.verdict = 'approve'
  AND cp.state IN ('missing', 'stale', 'resubmit', 'returned')
  AND NOT EXISTS (
      SELECT FROM work_run newer
      WHERE newer.task_id = r.task_id AND newer.part = r.part
        AND newer.parent_run_id IS NULL
        AND (newer.id > r.id OR newer.ended_at IS NULL)
  )
FOR SHARE OF r;

-- name: GetAttentionRetryDeadline :one
SELECT (clock_timestamp() + interval '30 minutes')::timestamptz AS deadline;

-- name: SetTaskAttentionOutcomeCard :exec
UPDATE task_attention
SET status = sqlc.arg(status)::text,
    outcome_kind = sqlc.arg(outcome_kind),
    outcome_ref = sqlc.arg(outcome_ref),
    action_card_id = sqlc.arg(action_card_id),
    completed_at = CASE WHEN sqlc.arg(status)::text = 'escalated' THEN clock_timestamp() END
WHERE id = sqlc.arg(id);

-- name: IssueAttentionRetryGrant :one
WITH grant_row AS (
    INSERT INTO attention_retry_grant (
        attention_id, project_id, task_id, part_key, plan_rev, task_rev,
        original_run_id, action_card_id, attempt_no, max_attempts, next_retry_at,
        expires_at, granted_by_actor, reason
    )
    SELECT sqlc.arg(attention_id),
           sqlc.arg(project_id),
           sqlc.arg(task_id),
           sqlc.arg(part_key),
           sqlc.arg(plan_rev),
           sqlc.arg(task_rev),
           sqlc.arg(original_run_id),
           c.id,
           sqlc.arg(attempt)::integer + 1,
           sqlc.arg(max_attempts),
           statement_timestamp(),
           c.expires_at,
           sqlc.arg(granted_by_actor)::text,
           sqlc.arg(reason)
    FROM coordinator_action_card c
    WHERE c.id = sqlc.arg(action_card_id)
      AND c.expires_at > statement_timestamp()
      AND btrim(sqlc.arg(granted_by_actor)::text) <> ''
    ON CONFLICT DO NOTHING
    RETURNING id
)
UPDATE task_attention a
SET status = 'completed',
    outcome_kind = 'retry_grant',
    completed_at = clock_timestamp()
FROM grant_row
WHERE a.id = sqlc.arg(attention_id)
RETURNING grant_row.id;

-- name: ConsumeAttentionRetryGrant :one
WITH instant AS (SELECT clock_timestamp() AS ts)
UPDATE attention_retry_grant g
SET status = 'consumed',
    consumed_at = instant.ts
FROM instant
WHERE g.id = $1
  AND (g.project_id, g.task_id, g.part_key, g.plan_rev, g.task_rev, g.original_run_id) = ($2, $3, $4, $5, $6, $7)
  AND g.status = 'granted'
  AND g.next_retry_at <= instant.ts
  AND instant.ts < g.expires_at
RETURNING g.id;

-- name: GetTaskAttentionWaitInfo :one
SELECT task_id,
       extract(epoch FROM (greatest(available_at, claim_until) - statement_timestamp()))::float8 AS wait_seconds
FROM task_attention
WHERE project_id = $1 AND id = $2
  AND status IN ('pending', 'deferred', 'claimed', 'routing');

-- name: LockAttentionForWorkerOutcome :one
SELECT a.id, a.source_letter_id, a.status, a.assigned_run_id,
       a.action_card_id, a.outcome_kind, a.outcome_ref, a.completed_at
FROM task_attention a
JOIN message_task mt ON mt.task_id = a.task_id AND mt.message_id = a.source_letter_id
JOIN letter l ON l.id = mt.message_id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE a.project_id = sqlc.arg(project_id) AND a.task_id = sqlc.arg(task_id) AND a.id = sqlc.arg(id)
  AND NOT l.private AND mp.confidentiality = 'public'
  AND mp.integrity = 'trusted' AND mp.authorship = 'human_direct'
FOR UPDATE OF a;

-- name: GetAttentionWorkerRun :one
SELECT r.id, r.part, r.plan_rev, r.holder, r.tainted,
       (r.ended_at IS NULL)::boolean AS active,
       EXISTS (
           SELECT FROM work_run newer
           WHERE newer.task_id = r.task_id AND newer.part = r.part
             AND newer.id > r.id AND newer.ended_at IS NULL
       )::boolean AS superseded
FROM work_run r
WHERE r.id = sqlc.arg(run_id)::bigint AND r.task_id = sqlc.arg(task_id)::uuid
FOR SHARE OF r;

-- name: VerifyAttentionReplyLetter :one
SELECT l.id
FROM letter l
JOIN message_task mt ON mt.message_id = l.id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE l.id = sqlc.arg(letter_id)::bigint
  AND mt.task_id = sqlc.arg(task_id)::uuid
  AND l.id <> sqlc.arg(source_letter_id)::bigint
  AND NOT l.private AND mp.confidentiality = 'public' AND mp.integrity = 'trusted';

-- name: VerifyAttentionReviewRequest :one
SELECT id FROM review_request WHERE id = sqlc.arg(review_id)::bigint AND task_id = sqlc.arg(task_id)::uuid;

-- name: SetTaskAttentionWorkerOutcome :one
UPDATE task_attention
SET status = sqlc.arg(status)::text,
    outcome_kind = sqlc.arg(outcome_kind)::text,
    outcome_ref = sqlc.arg(outcome_ref)::text,
    action_card_id = sqlc.narg(action_card_id),
    completed_at = clock_timestamp()
WHERE project_id = sqlc.arg(project_id) AND task_id = sqlc.arg(task_id) AND id = sqlc.arg(id)
  AND status = 'waiting_worker' AND assigned_run_id = sqlc.arg(assigned_run_id)::bigint
RETURNING completed_at;

-- name: ListOpenWorkerAttentionForSubmit :many
SELECT a.id, a.source_letter_id, i.number
FROM task_attention a
JOIN item i ON i.task_id = a.task_id
JOIN message_task mt ON mt.task_id = a.task_id AND mt.message_id = a.source_letter_id
JOIN letter l ON l.id = mt.message_id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE a.project_id = sqlc.arg(project_id) AND a.task_id = sqlc.arg(task_id)
  AND a.assigned_run_id = sqlc.arg(run_id)::bigint AND a.status = 'waiting_worker'
  AND NOT l.private AND mp.confidentiality = 'public'
  AND mp.integrity = 'trusted' AND mp.authorship = 'human_direct'
ORDER BY a.created_at, a.id;
