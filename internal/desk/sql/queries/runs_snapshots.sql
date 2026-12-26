-- Two-tier sub-commit snapshot queries (ADR-0063 §3 / ADR-0061 Phase 2.1).
-- All read queries operate purely on PostgreSQL tables without spawning Git subprocesses.

-- name: RunSnapshotGetRunMeta :one
SELECT u.id,
       u.task_id::text AS task_id,
       i.number AS task_number,
       u.plan_rev,
       u.part,
       i.repo,
       i.branch AS target_branch,
       u.root,
       u.branch,
       u.base_sha,
       u.holder,
       u.ended_at,
       coalesce(u.outcome, '')::text AS outcome,
       coalesce(u.request_id, 0)::bigint AS request_id,
       u.session_mode,
       coalesce(u.allowed_paths, s_cur.paths, s_run.paths, '[]'::jsonb)::jsonb AS allowed_paths
FROM work_run u
JOIN item i ON i.task_id = u.task_id
LEFT JOIN current_plan p ON p.task_id = u.task_id
LEFT JOIN desk_scope s_cur ON (s_cur.task_id, s_cur.plan_rev, s_cur.part) = (u.task_id, p.plan_rev, u.part)
LEFT JOIN desk_scope s_run ON (s_run.task_id, s_run.plan_rev, s_run.part) = (u.task_id, u.plan_rev, u.part)
WHERE u.id = $1;

-- name: RunSnapshotLockRun :one
SELECT u.id,
       u.task_id::text AS task_id,
       i.number AS task_number,
       u.plan_rev,
       u.part,
       i.repo,
       i.branch AS target_branch,
       u.root,
       u.branch,
       u.base_sha,
       u.holder,
       u.ended_at,
       coalesce(u.outcome, '')::text AS outcome,
       coalesce(u.request_id, 0)::bigint AS request_id,
       u.session_mode,
       coalesce(u.allowed_paths, s_cur.paths, s_run.paths, '[]'::jsonb)::jsonb AS allowed_paths
FROM work_run u
JOIN item i ON i.task_id = u.task_id
LEFT JOIN current_plan p ON p.task_id = u.task_id
LEFT JOIN desk_scope s_cur ON (s_cur.task_id, s_cur.plan_rev, s_cur.part) = (u.task_id, p.plan_rev, u.part)
LEFT JOIN desk_scope s_run ON (s_run.task_id, s_run.plan_rev, s_run.part) = (u.task_id, u.plan_rev, u.part)
WHERE u.id = $1
FOR UPDATE OF u;

-- name: RunSnapshotListActiveRunIDsByRepo :many
SELECT u.id
FROM work_run u
JOIN item i ON i.task_id = u.task_id
WHERE i.repo = $1
  AND u.ended_at IS NULL
ORDER BY u.id ASC;

-- name: RunWriteBlobSnapshotInsert :one
INSERT INTO run_write_blob_snapshot (
    run_id, task_id, part, repo, seq, tool_call_id, file_path,
    prev_blob_oid, new_blob_oid, origin_kind
) VALUES (
    sqlc.arg(run_id)::bigint,
    sqlc.arg(task_id)::uuid,
    sqlc.arg(part)::text,
    sqlc.arg(repo)::text,
    CASE
        WHEN sqlc.arg(seq)::bigint > 0 THEN sqlc.arg(seq)::bigint
        ELSE COALESCE((
            SELECT MAX(s.seq)
            FROM run_write_blob_snapshot s
            WHERE s.run_id = sqlc.arg(run_id)::bigint
        ), 0) + 1
    END,
    sqlc.arg(tool_call_id)::text,
    sqlc.arg(file_path)::text,
    COALESCE(
        NULLIF(sqlc.arg(prev_blob_oid)::text, ''),
        (
            SELECT s.new_blob_oid
            FROM run_write_blob_snapshot s
            WHERE s.run_id = sqlc.arg(run_id)::bigint
              AND s.file_path = sqlc.arg(file_path)::text
            ORDER BY s.seq DESC
            LIMIT 1
        ),
        ''
    ),
    sqlc.arg(new_blob_oid)::text,
    COALESCE(NULLIF(btrim(sqlc.arg(origin_kind)::text), ''), 'agent_observed')
)
RETURNING id, run_id, task_id, part, repo, seq, tool_call_id, file_path,
          prev_blob_oid, new_blob_oid, origin_kind, created_at;

-- name: RunWriteBlobSnapshotListByRun :many
SELECT id, run_id, task_id, part, repo, seq, tool_call_id, file_path,
       prev_blob_oid, new_blob_oid, origin_kind, created_at
FROM run_write_blob_snapshot
WHERE run_id = sqlc.arg(run_id)::bigint
  AND seq > sqlc.arg(after_seq)::bigint
  AND (sqlc.arg(file_path)::text = '' OR file_path = sqlc.arg(file_path)::text)
ORDER BY seq ASC
LIMIT CASE WHEN sqlc.arg(limit_rows)::integer > 0 THEN sqlc.arg(limit_rows)::integer ELSE 1000 END;

-- name: RunWriteBlobSnapshotListByTask :many
SELECT id, run_id, task_id, part, repo, seq, tool_call_id, file_path,
       prev_blob_oid, new_blob_oid, origin_kind, created_at
FROM run_write_blob_snapshot
WHERE task_id = sqlc.arg(task_id)::uuid
  AND (sqlc.arg(part)::text = '' OR part = sqlc.arg(part)::text)
ORDER BY id ASC
LIMIT CASE WHEN sqlc.arg(limit_rows)::integer > 0 THEN sqlc.arg(limit_rows)::integer ELSE 1000 END;

-- name: RunWriteBlobSnapshotGetLatestByFile :one
SELECT id, run_id, task_id, part, repo, seq, tool_call_id, file_path,
       prev_blob_oid, new_blob_oid, origin_kind, created_at
FROM run_write_blob_snapshot
WHERE run_id = $1
  AND file_path = $2
ORDER BY seq DESC
LIMIT 1;

-- name: RunWriteBlobSnapshotCountByRun :one
SELECT count(*)::bigint
FROM run_write_blob_snapshot
WHERE run_id = $1;

-- name: RunLiveSnapshotInsert :one
INSERT INTO run_live_snapshot (
    run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha,
    file_blobs, trigger_kind, origin_kind, actor_kind
) VALUES (
    sqlc.arg(run_id)::bigint,
    sqlc.arg(task_id)::uuid,
    sqlc.arg(part)::text,
    sqlc.arg(repo)::text,
    CASE
        WHEN sqlc.arg(seq)::bigint > 0 THEN sqlc.arg(seq)::bigint
        ELSE COALESCE((
            SELECT MAX(s.seq)
            FROM run_live_snapshot s
            WHERE s.run_id = sqlc.arg(run_id)::bigint
        ), 0) + 1
    END,
    sqlc.arg(base_sha)::text,
    COALESCE(
        NULLIF(sqlc.arg(parent_tree_sha)::text, ''),
        (
            SELECT s.tree_sha
            FROM run_live_snapshot s
            WHERE s.run_id = sqlc.arg(run_id)::bigint
            ORDER BY s.seq DESC
            LIMIT 1
        ),
        ''
    ),
    sqlc.arg(tree_sha)::text,
    COALESCE(sqlc.narg(file_blobs)::jsonb, '{}'::jsonb),
    sqlc.arg(trigger_kind)::text,
    COALESCE(NULLIF(btrim(sqlc.arg(origin_kind)::text), ''), 'agent_observed'),
    COALESCE(NULLIF(btrim(sqlc.arg(actor_kind)::text), ''), 'agent')
)
RETURNING id, run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha,
          file_blobs, changed_files, trigger_kind, origin_kind, actor_kind,
          actor_id, reason, a0_invalidated, created_at;

-- name: RunLiveSnapshotGetByID :one
SELECT id, run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha,
       file_blobs, changed_files, trigger_kind, origin_kind, actor_kind,
       actor_id, reason, a0_invalidated, created_at
FROM run_live_snapshot
WHERE id = $1;

-- name: RunLiveSnapshotGetByRunSeq :one
SELECT id, run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha,
       file_blobs, changed_files, trigger_kind, origin_kind, actor_kind,
       actor_id, reason, a0_invalidated, created_at
FROM run_live_snapshot
WHERE run_id = $1
  AND seq = $2;

-- name: RunLiveSnapshotGetLatestByRun :one
SELECT id, run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha,
       file_blobs, changed_files, trigger_kind, origin_kind, actor_kind,
       actor_id, reason, a0_invalidated, created_at
FROM run_live_snapshot
WHERE run_id = $1
ORDER BY seq DESC
LIMIT 1;

-- name: RunLiveSnapshotListByRun :many
SELECT id, run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha,
       file_blobs, changed_files, trigger_kind, origin_kind, actor_kind,
       actor_id, reason, a0_invalidated, created_at
FROM run_live_snapshot
WHERE run_id = sqlc.arg(run_id)::bigint
  AND seq > sqlc.arg(after_seq)::bigint
  AND (sqlc.arg(trigger_kind)::text = '' OR trigger_kind = sqlc.arg(trigger_kind)::text)
ORDER BY seq ASC
LIMIT CASE WHEN sqlc.arg(limit_rows)::integer > 0 THEN sqlc.arg(limit_rows)::integer ELSE 1000 END;

-- name: RunLiveSnapshotListByTask :many
SELECT id, run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha,
       file_blobs, changed_files, trigger_kind, origin_kind, actor_kind,
       actor_id, reason, a0_invalidated, created_at
FROM run_live_snapshot
WHERE task_id = sqlc.arg(task_id)::uuid
  AND (sqlc.arg(part)::text = '' OR part = sqlc.arg(part)::text)
ORDER BY id ASC
LIMIT CASE WHEN sqlc.arg(limit_rows)::integer > 0 THEN sqlc.arg(limit_rows)::integer ELSE 1000 END;

-- name: RunLiveSnapshotCountByRun :one
SELECT count(*)::bigint
FROM run_live_snapshot
WHERE run_id = $1;
