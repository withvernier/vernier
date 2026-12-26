-- Work run lifecycle, scope overlap, dependency, and write-check queries
-- Sources: internal/desk/run.go, internal/desk/writecheck.go
-- Note: Desk revision share-locks in writecheck.go reuse LockDeskRevForShare from meta.sql.

-- name: RunGetStartCandidate :one
SELECT p.plan_rev::integer AS plan_rev,
       i.repo,
       i.branch AS target_branch,
       coalesce(b.paths, '[]'::jsonb)::jsonb AS paths,
       coalesce((plan_sub.body::jsonb -> (substring(a.part, 2)::int - 1)) -> 'Depends', '[]'::jsonb)::jsonb AS depends,
       t.owner_id,
       r.reviewer
FROM current_plan p
JOIN task t ON t.id = p.task_id
JOIN review_request r ON r.id = p.request_id
JOIN submission plan_sub ON plan_sub.request_id = p.request_id
JOIN item i ON i.task_id = p.task_id
JOIN current_part a ON a.task_id = p.task_id AND a.plan_rev = p.plan_rev
LEFT JOIN desk_scope b ON (b.task_id, b.plan_rev, b.part) = (p.task_id, p.plan_rev, a.part)
WHERE p.task_id = sqlc.arg(task_id)::uuid
  AND t.closed_status IS NULL
  AND p.verdict = 'approve'
  AND a.part = sqlc.arg(part)::text
  AND a.state IN ('missing', 'stale', 'resubmit', 'returned');

-- name: RunFindBusyByHolder :one
SELECT i.number, u.part
FROM work_run u
JOIN item i ON i.task_id = u.task_id
WHERE u.holder = $1
  AND u.ended_at IS NULL
ORDER BY u.id
LIMIT 1;

-- name: RunFindActiveOccupation :one
SELECT i.number, u.part, u.root, u.branch, u.holder
FROM work_run u
JOIN item i ON i.task_id = u.task_id
WHERE u.ended_at IS NULL
  AND ((u.task_id = $1 AND u.part = $2) OR u.root = $3 OR u.branch = $4)
ORDER BY u.id
LIMIT 1;

-- name: RunGetLatestEndedTaint :one
SELECT tainted, taint_source, tainted_at, taint_endorsed_at, taint_endorsed_by
FROM work_run
WHERE task_id = $1
  AND part = $2
  AND ended_at IS NOT NULL
ORDER BY id DESC
LIMIT 1;

-- name: RunInsertWithTaint :one
INSERT INTO work_run (
    task_id, plan_rev, part, root, branch, base_sha, holder,
    tainted, taint_source, tainted_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT DO NOTHING
RETURNING id;

-- name: RunGetPartState :one
SELECT state::text AS state
FROM current_part
WHERE task_id = sqlc.arg(task_id)::uuid
  AND plan_rev = sqlc.arg(plan_rev)::integer
  AND part = sqlc.arg(part)::text;

-- name: RunGetCrossTaskPartState :one
SELECT a.state::text AS state
FROM item i
JOIN current_plan p ON p.task_id = i.task_id AND p.verdict = 'approve'
JOIN current_part a ON a.task_id = p.task_id AND a.plan_rev = p.plan_rev AND a.part = sqlc.arg(part)::text
WHERE i.number = sqlc.arg(task_number)::integer;

-- name: RunGetTaskProgressState :one
SELECT w.state::text AS state
FROM item i
JOIN work_progress w ON w.task_id = i.task_id
WHERE i.number = $1;

-- name: RunListActiveScopesByRepo :many
SELECT i.number,
       u.part,
       u.holder,
       coalesce(u.allowed_paths, b.paths, '[]'::jsonb)::jsonb AS paths
FROM work_run u
JOIN item i ON i.task_id = u.task_id
LEFT JOIN desk_scope b ON (b.task_id, b.plan_rev, b.part) = (u.task_id, u.plan_rev, u.part)
WHERE i.repo = $1
  AND u.ended_at IS NULL
  AND u.id <> $2
ORDER BY u.id;

-- name: RunGetActiveBinding :one
SELECT u.plan_rev,
       i.repo,
       i.branch AS target_branch,
       i.updated_rev,
       u.root,
       u.branch,
       u.base_sha,
       u.holder,
       u.hold_active,
       coalesce(u.allowed_paths, b.paths)::jsonb AS paths
FROM work_run u
JOIN item i ON i.task_id = u.task_id
JOIN current_plan p ON p.task_id = u.task_id AND p.plan_rev = u.plan_rev
JOIN desk_scope b ON (b.task_id, b.plan_rev, b.part) = (u.task_id, u.plan_rev, u.part)
JOIN current_part a ON a.task_id = u.task_id AND a.plan_rev = u.plan_rev AND a.part = u.part
WHERE u.id = $1
  AND u.task_id = $2
  AND u.part = $3
  AND u.ended_at IS NULL
  AND p.verdict = 'approve'
  AND a.state IN ('missing', 'stale', 'resubmit', 'returned');

-- name: RunGetActiveParentForWave :one
SELECT u.task_id::text AS task_id,
       i.number,
       u.plan_rev,
       u.part,
       i.repo,
       i.branch AS target_branch,
       u.root,
       u.branch,
       u.base_sha,
       u.holder,
       u.session_mode,
       coalesce(u.allowed_paths, b.paths, '[]'::jsonb)::jsonb AS allowed_paths
FROM work_run u
JOIN item i ON i.task_id = u.task_id
LEFT JOIN desk_scope b ON (b.task_id, b.plan_rev, b.part) = (u.task_id, u.plan_rev, u.part)
WHERE u.id = $1
  AND u.ended_at IS NULL;

-- name: RunGetTaskRepo :one
SELECT repo
FROM item
WHERE task_id = $1;

-- name: RunLockActiveHolder :one
SELECT holder
FROM work_run
WHERE id = $1
  AND task_id = $2
  AND ended_at IS NULL
FOR UPDATE;

-- name: RunEnd :one
UPDATE work_run
SET ended_at = clock_timestamp(),
    hold_active = false,
    outcome = CASE WHEN sqlc.arg(request_id)::bigint = 0 THEN 'stopped' ELSE 'submitted' END,
    request_id = nullif(sqlc.arg(request_id)::bigint, 0)
WHERE id = sqlc.arg(id)::bigint
  AND task_id = sqlc.arg(task_id)::uuid
  AND ended_at IS NULL
RETURNING id;

-- name: RunCancelPendingHandoffs :exec
UPDATE run_handoff
SET status = 'cancelled',
    resolved_at = clock_timestamp()
WHERE run_id = $1
  AND status = 'pending';

-- name: RunLockForHold :one
SELECT u.id, u.task_id::text AS task_id, i.number, u.part, u.plan_rev, i.repo, i.branch AS target_branch, u.root, u.branch, u.base_sha, u.holder, u.tainted, u.taint_endorsed_at, u.taint_endorsed_by, u.hold_active, u.hold_actor_id, u.hold_checkpoint_tree_sha, coalesce(p.verdict, '')::text AS verdict, coalesce(a.state, '')::text AS part_state, coalesce(g.status, '')::text AS critical_status, coalesce(u.allowed_paths, s_cur.paths, s_run.paths, '[]'::jsonb)::jsonb AS allowed_paths
FROM work_run u
JOIN item i ON i.task_id = u.task_id
LEFT JOIN current_plan p ON p.task_id = u.task_id
LEFT JOIN part_progress a ON a.task_id = u.task_id AND a.part = u.part
LEFT JOIN critical_gate g ON g.task_id = u.task_id AND g.part = u.part
LEFT JOIN desk_scope s_cur ON (s_cur.task_id, s_cur.plan_rev, s_cur.part) = (u.task_id, p.plan_rev, u.part)
LEFT JOIN desk_scope s_run ON (s_run.task_id, s_run.plan_rev, s_run.part) = (u.task_id, u.plan_rev, u.part)
WHERE u.id = $1 AND u.ended_at IS NULL
FOR UPDATE OF u;
