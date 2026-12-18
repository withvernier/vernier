-- Consultation and work_run handoff offer/accept/decline/cancel queries
-- Source: internal/desk/handoff.go
-- Note: Inserting the recipient work_run reuses RunInsertWithTaint from runs.sql.

-- name: HandoffGetTaskTitle :one
SELECT title
FROM task
WHERE id = $1;

-- name: HandoffGetPublicTaskLetterTitle :one
SELECT l.title
FROM letter l
JOIN message_task mt ON mt.message_id = l.id
WHERE l.id = $1
  AND mt.task_id = $2
  AND l.private = false;

-- name: HandoffLockRunForOffer :one
SELECT u.plan_rev,
       u.holder,
       u.root,
       u.branch,
       u.base_sha,
       i.repo,
       i.branch AS target_branch,
       b.paths::jsonb AS paths,
       t.owner_id,
       r.reviewer
FROM work_run u
JOIN task t ON t.id = u.task_id
JOIN item i ON i.task_id = u.task_id
JOIN current_plan p ON p.task_id = u.task_id AND p.plan_rev = u.plan_rev
JOIN review_request r ON r.id = p.request_id
JOIN current_part a ON a.task_id = u.task_id AND a.plan_rev = u.plan_rev AND a.part = u.part
JOIN desk_scope b ON (b.task_id, b.plan_rev, b.part) = (u.task_id, u.plan_rev, u.part)
WHERE u.id = $1
  AND u.task_id = $2
  AND u.part = $3
  AND u.ended_at IS NULL
  AND p.verdict = 'approve'
  AND a.state IN ('missing', 'stale', 'resubmit', 'returned')
FOR UPDATE OF u;

-- name: HandoffInsertOffer :one
INSERT INTO run_handoff (run_id, task_id, plan_rev, part, from_holder, to_holder, summary)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT DO NOTHING
RETURNING id;

-- name: HandoffListActiveRunsByTask :many
SELECT id, part, holder, root, branch
FROM work_run
WHERE task_id = $1
  AND ended_at IS NULL
ORDER BY id;

-- name: HandoffListOpenCriticalGates :many
SELECT part::text AS part,
       letter_id::bigint AS letter_id,
       status::text AS status
FROM critical_gate
WHERE task_id = sqlc.arg(task_id)::uuid
  AND status <> 'approved'
ORDER BY part;

-- name: HandoffListOpenPublicQuestions :many
SELECT l.id, l.title
FROM question q
JOIN letter l ON l.id = q.letter_id
JOIN message_task mt ON mt.message_id = l.id
LEFT JOIN current_plan cp ON cp.task_id = mt.task_id
WHERE mt.task_id = $1
  AND l.private = false
  AND q.answer IS NULL
  AND q.plan_rev IS NOT DISTINCT FROM coalesce(cp.plan_rev, 0)
ORDER BY l.id;

-- name: HandoffLockPending :one
SELECT run_id, plan_rev, part, from_holder, to_holder
FROM run_handoff
WHERE id = $1
  AND task_id = $2
  AND status = 'pending'
FOR UPDATE;

-- name: HandoffDecline :exec
UPDATE run_handoff
SET status = 'declined',
    reason = $2,
    resolved_at = clock_timestamp()
WHERE id = $1
  AND status = 'pending';

-- name: HandoffCancel :exec
UPDATE run_handoff
SET status = 'cancelled',
    reason = $2,
    resolved_at = clock_timestamp()
WHERE id = $1
  AND status = 'pending';

-- name: HandoffLockRunForAccept :one
SELECT u.holder,
       u.root,
       u.branch,
       u.base_sha,
       i.repo,
       i.branch AS target_branch,
       b.paths::jsonb AS paths,
       t.owner_id,
       r.reviewer
FROM work_run u
JOIN task t ON t.id = u.task_id
JOIN item i ON i.task_id = u.task_id
JOIN current_plan p ON p.task_id = u.task_id AND p.plan_rev = u.plan_rev
JOIN review_request r ON r.id = p.request_id
JOIN current_part a ON a.task_id = u.task_id AND a.plan_rev = u.plan_rev AND a.part = u.part
JOIN desk_scope b ON (b.task_id, b.plan_rev, b.part) = (u.task_id, u.plan_rev, u.part)
WHERE u.id = $1
  AND u.task_id = $2
  AND u.plan_rev = $3
  AND u.part = $4
  AND u.ended_at IS NULL
  AND p.verdict = 'approve'
  AND a.state IN ('missing', 'stale', 'resubmit', 'returned')
FOR UPDATE OF u;

-- name: HandoffIsTargetOccupied :one
SELECT EXISTS(
    SELECT 1
    FROM work_run
    WHERE ended_at IS NULL
      AND id <> $1
      AND (root = $2 OR branch = $3 OR (task_id = $4 AND part = $5))
)::boolean AS occupied;

-- name: HandoffRevokeOldRun :one
UPDATE work_run
SET ended_at = clock_timestamp(),
    outcome = 'handed_off'
WHERE id = $1
  AND task_id = $2
  AND ended_at IS NULL
RETURNING id, tainted, taint_source, tainted_at, taint_endorsed_at, taint_endorsed_by;

-- name: HandoffAccept :one
UPDATE run_handoff
SET status = 'accepted',
    resolved_at = clock_timestamp(),
    new_run_id = sqlc.arg(new_run_id)::bigint,
    reason = sqlc.arg(reason)::text
WHERE id = sqlc.arg(id)::bigint
  AND status = 'pending'
RETURNING id;
