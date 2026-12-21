-- Pair fast-track mode and parallel wave worker queries
-- Sources: internal/desk/pair.go, internal/desk/wave.go
-- Note: Desk revision locks/bumps reuse LockDeskRevForUpdate and BumpDeskRev from meta.sql;
--       check_attempt/check_outcome inserts reuse HookInsertCheckAttempt and HookInsertCheckOutcome from runs_hooks.sql.

-- name: PairFindActiveOccupation :one
SELECT i.number, u.part, u.root, u.branch, u.holder
FROM work_run u
JOIN item i ON i.task_id = u.task_id
WHERE u.ended_at IS NULL
  AND (u.root = $1 OR u.branch = $2)
ORDER BY u.id
LIMIT 1;

-- name: PairGetTaskNumber :one
SELECT number
FROM item
WHERE task_id = $1;

-- name: PairInsertRun :one
INSERT INTO work_run (task_id, plan_rev, part, root, branch, base_sha, holder, session_mode)
VALUES ($1, 1, 'R1', $2, $3, $4, $5, 'pair')
ON CONFLICT DO NOTHING
RETURNING id;

-- name: PairLockActiveRun :one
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
  AND u.ended_at IS NULL
FOR UPDATE OF u;

-- name: PairInsertCheckOutcome :exec
INSERT INTO run_check_outcome (
    run_id, task_id, plan_rev, part, check_key, source, code_sha, tree_sha,
    passed, exit_code, duration_ms, evidence_ref, output_excerpt
) VALUES ($1, $2, $3, $4, 'pair_checks', 'pair_finish', $5, $6, $7, $8, 0, $9, '');

-- name: PairInsertTestGuardOutcome :exec
INSERT INTO test_guard_outcome (
    task_id, plan_rev, part, run_id, request_id,
    code_sha, findings_digest, passed, waived_by_letter,
    findings, evidence_ref
) VALUES (
    sqlc.arg(task_id), sqlc.arg(plan_rev), sqlc.arg(part),
    sqlc.arg(run_id)::bigint, sqlc.arg(request_id)::bigint,
    sqlc.arg(code_sha), sqlc.arg(findings_digest), sqlc.arg(passed), NULL,
    sqlc.arg(findings)::jsonb, sqlc.arg(evidence_ref)
);

-- name: PairInsertMergeLog :exec
INSERT INTO harness_merge_log (
    repo, branch, applied_sha, source_sha, merge_kind, task_id, request_id
) VALUES (
    sqlc.arg(repo), sqlc.arg(branch), sqlc.arg(applied_sha), sqlc.arg(source_sha),
    'pair', sqlc.arg(task_id)::uuid, sqlc.arg(request_id)::bigint
)
ON CONFLICT DO NOTHING;

-- name: PairLockActiveRunForAbort :one
SELECT u.task_id::text AS task_id,
       i.number,
       u.holder,
       u.session_mode
FROM work_run u
JOIN item i ON i.task_id = u.task_id
WHERE u.id = $1
  AND u.ended_at IS NULL
FOR UPDATE OF u;

-- name: WaveGenUUID :one
SELECT gen_random_uuid()::text AS wave_id;

-- name: WaveInsertWorkerRun :one
INSERT INTO work_run (
    task_id, plan_rev, part, root, branch, base_sha, holder,
    session_mode, wave_id, parent_run_id, allowed_paths, convention_block
) VALUES (
    sqlc.arg(task_id), sqlc.arg(plan_rev), sqlc.arg(part),
    sqlc.arg(root), sqlc.arg(branch), sqlc.arg(base_sha), sqlc.arg(holder),
    sqlc.arg(session_mode), sqlc.arg(wave_id)::uuid, sqlc.arg(parent_run_id)::bigint,
    sqlc.arg(allowed_paths)::jsonb, sqlc.arg(convention_block)
)
ON CONFLICT DO NOTHING
RETURNING id, started_at;

-- name: WaveFindActiveOccupation :one
SELECT id, root, branch
FROM work_run
WHERE ended_at IS NULL
  AND (root = $1 OR branch = $2)
ORDER BY id
LIMIT 1;

-- name: WaveListActiveWorkersByTask :many
SELECT id,
       holder,
       coalesce(allowed_paths, '[]'::jsonb)::jsonb AS allowed_paths
FROM work_run
WHERE task_id = $1
  AND ended_at IS NULL
  AND parent_run_id IS NOT NULL;

-- name: WaveListWorkersByWaveID :many
SELECT u.id,
       coalesce(u.parent_run_id, 0)::bigint AS parent_run_id,
       u.task_id::text AS task_id,
       i.number,
       u.part,
       u.session_mode,
       u.holder,
       u.root,
       u.branch,
       u.base_sha,
       coalesce(u.allowed_paths, '[]'::jsonb)::jsonb AS allowed_paths,
       u.convention_block,
       u.tainted,
       coalesce(u.taint_source, '')::text AS taint_source,
       u.tainted_at,
       u.taint_endorsed_at,
       coalesce(u.taint_endorsed_by, '')::text AS taint_endorsed_by,
       coalesce(u.outcome, '')::text AS outcome,
       u.started_at,
       u.ended_at
FROM work_run u
JOIN item i ON i.task_id = u.task_id
WHERE u.wave_id = sqlc.arg(wave_id)::uuid
ORDER BY u.id ASC;

-- name: WorkRunGetConventionBlock :one
SELECT convention_block
FROM work_run
WHERE id = $1;

-- name: WaveGetParentRunTaint :one
SELECT session_mode, tainted, taint_source, tainted_at, taint_endorsed_at, taint_endorsed_by
FROM work_run
WHERE id = $1;

-- name: PairInsertResultRange :exec
INSERT INTO pair_result_range (request_id, repo, base_sha, tip_sha, tree_sha, commits)
VALUES ($1, $2, $3, $4, $5, sqlc.arg(commits)::jsonb);

-- name: PairFindBlockedCommit :one
SELECT c.sha::text AS sha, i.number, COALESCE(r.part, '')::text AS part, COALESCE(d.verdict, 'review')::text AS status
FROM review_request r JOIN item i ON i.task_id = r.task_id LEFT JOIN decision d ON d.request_id = r.id LEFT JOIN pair_result_range pr ON pr.request_id = r.id
CROSS JOIN LATERAL (SELECT r.commits ->> sqlc.arg(repo)::text AS sha UNION SELECT jsonb_array_elements_text(COALESCE(pr.commits, '[]'::jsonb)) AS sha) c
WHERE r.part IS NOT NULL AND (i.repo = sqlc.arg(repo)::text OR pr.repo = sqlc.arg(repo)::text) AND c.sha = ANY(sqlc.arg(commits)::text[]) AND (r.task_id <> sqlc.arg(task_id)::uuid OR d.verdict = 'return')
ORDER BY r.id DESC LIMIT 1;
