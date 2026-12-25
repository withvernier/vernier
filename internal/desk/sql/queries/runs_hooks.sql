-- Hook binding lookup and authoritative Stop-gate check outcome queries
-- Sources: internal/desk/api_hook.go, internal/desk/hook_checks.go
-- Note: Desk revision reads/locks/bumps reuse GetDeskRev, LockDeskRevForUpdate, BumpDeskRev from meta.sql.

-- name: HookListActiveBindings :many
SELECT u.id,
       u.task_id::text AS task_id,
       i.number,
       u.part,
       u.plan_rev,
       u.root,
       u.branch,
       u.base_sha,
       u.holder,
       u.session_mode,
       coalesce(u.wave_id::text, '')::text AS wave_id,
       u.parent_run_id,
       u.tainted,
       coalesce(u.taint_source, '')::text AS taint_source,
       u.tainted_at,
       u.taint_endorsed_at,
       coalesce(u.taint_endorsed_by, '')::text AS taint_endorsed_by,
       coalesce(p.verdict, '')::text AS verdict,
       coalesce(a.state, '')::text AS part_state,
       coalesce(g.status, '')::text AS critical_status,
       coalesce(u.allowed_paths, s_cur.paths, s_run.paths, '[]'::jsonb)::jsonb AS allowed_paths
FROM work_run u
JOIN item i ON i.task_id = u.task_id
LEFT JOIN current_plan p ON p.task_id = u.task_id
LEFT JOIN part_progress a ON a.task_id = u.task_id AND a.part = u.part
LEFT JOIN critical_gate g ON g.task_id = u.task_id AND g.part = u.part
LEFT JOIN desk_scope s_cur ON (s_cur.task_id, s_cur.plan_rev, s_cur.part) = (u.task_id, p.plan_rev, u.part)
LEFT JOIN desk_scope s_run ON (s_run.task_id, s_run.plan_rev, s_run.part) = (u.task_id, u.plan_rev, u.part)
WHERE u.ended_at IS NULL
  AND (sqlc.arg(run_id)::bigint = 0 OR u.id = sqlc.arg(run_id)::bigint)
  AND (sqlc.arg(part)::text = '' OR u.part = sqlc.arg(part)::text)
  AND (
      sqlc.arg(task_filter)::text = ''
      OR u.task_id::text = sqlc.arg(task_filter)::text
      OR ('VRN-' || i.number) = sqlc.arg(task_filter)::text
  )
ORDER BY i.number ASC, u.id ASC;

-- name: HookGetActiveRunForOutcome :one
SELECT u.plan_rev,
       i.repo,
       i.branch AS target_branch,
       i.updated_rev,
       u.root,
       u.branch,
       u.base_sha,
       u.holder,
       b.paths::jsonb AS paths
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
  AND a.state IN ('missing', 'stale', 'resubmit', 'returned', 'review');

-- name: HookLockActiveRunForOutcome :one
SELECT u.plan_rev,
       i.repo,
       i.branch AS target_branch,
       i.updated_rev,
       u.root,
       u.branch,
       u.base_sha,
       u.holder,
       b.paths::jsonb AS paths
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
  AND a.state IN ('missing', 'stale', 'resubmit', 'returned', 'review')
FOR UPDATE OF u;

-- name: HookGetOpenReviewRequest :one
SELECT r.id
FROM review_request r
LEFT JOIN decision d ON d.request_id = r.id
WHERE r.task_id = $1
  AND r.plan_rev = $2
  AND r.part = $3
  AND d.request_id IS NULL
ORDER BY r.id DESC
LIMIT 1;

-- name: HookInsertRunCheckOutcome :one
INSERT INTO run_check_outcome (
    run_id, task_id, plan_rev, part, check_key, source, code_sha, tree_sha,
    passed, exit_code, duration_ms, evidence_ref, output_excerpt, command, facts_json
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8,
    $9, $10, $11, $12, $13,
    sqlc.arg(command)::text,
    sqlc.narg(facts_json)::jsonb
)
RETURNING id;

-- name: HookInsertCheckAttempt :one
INSERT INTO check_attempt (request_id, check_key)
VALUES ($1, $2)
RETURNING id;

-- name: HookInsertCheckOutcome :exec
INSERT INTO check_outcome (attempt_id, passed, evidence_ref)
VALUES ($1, $2, $3);

-- name: HookListPendingAttentionByRuns :many
SELECT a.id,
       COALESCE(a.assigned_run_id, 0)::bigint AS assigned_run_id,
       a.source_letter_id,
       left(l.title, 1024)::text AS title,
       left(l.body, 2048)::text AS body,
       (length(l.title) > 1024 OR length(l.body) > 2048)::boolean AS truncated,
       a.created_at
FROM task_attention a
JOIN desk_project dp ON dp.project_id = a.project_id
JOIN work_run r ON r.id = a.assigned_run_id AND r.task_id = a.task_id AND r.ended_at IS NULL
JOIN message_task mt ON mt.task_id = a.task_id AND mt.message_id = a.source_letter_id
JOIN letter l ON l.id = mt.message_id
JOIN message_provenance mp ON mp.message_id = l.id
WHERE a.assigned_run_id = ANY(sqlc.arg(run_ids)::bigint[])
  AND a.status = 'waiting_worker'
  AND NOT l.private
  AND mp.confidentiality = 'public'
  AND mp.integrity = 'trusted'
  AND mp.authorship = 'human_direct'
ORDER BY a.created_at ASC, a.id ASC;
