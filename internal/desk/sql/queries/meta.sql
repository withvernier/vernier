-- name: GetDeskRev :one
SELECT rev FROM desk_meta;

-- name: GetDeskSchemaVersion :one
SELECT schema_version FROM desk_meta;

-- name: LockDeskRevForUpdate :one
SELECT rev FROM desk_meta FOR UPDATE;

-- name: LockDeskRevForShare :one
SELECT rev FROM desk_meta FOR SHARE;

-- name: BumpDeskRev :one
UPDATE desk_meta SET rev = rev + 1 RETURNING rev;

-- name: GetItemRev :one
SELECT task_rev, updated_rev
FROM item
WHERE task_id = sqlc.arg(task_id)::uuid;

-- name: LockItemRevForUpdate :one
SELECT task_rev, updated_rev
FROM item
WHERE task_id = sqlc.arg(task_id)::uuid
FOR UPDATE;

-- name: BumpItemRev :one
UPDATE item
SET task_rev = task_rev + 1,
    updated_rev = GREATEST(updated_rev, sqlc.arg(global_rev)::bigint)
WHERE task_id = sqlc.arg(task_id)::uuid
RETURNING task_rev;

-- name: LockRepoAdvisory :exec
SELECT pg_advisory_xact_lock(hashtext(sqlc.arg(repo)::text));

-- name: GetMessageTaskID :one
SELECT task_id::text AS task_id
FROM message_task
WHERE message_id = $1
LIMIT 1;

-- name: InsertDeskProject :exec
INSERT INTO desk_project (repo) VALUES ($1);

-- name: GetBoundProjectRepo :one
SELECT repo FROM desk_project LIMIT 1;

-- name: GetProjectIdentity :one
SELECT p.project_id, p.repository_id
FROM desk_project p
WHERE p.repo = $1
  AND p.project_id <> p.repository_id
  AND (SELECT count(*) FROM desk_project) = 1;

-- name: InitProjectBranches :one
UPDATE desk_project
SET base_branch = CASE WHEN btrim(base_branch) = '' THEN sqlc.arg(default_branch)::text ELSE base_branch END,
    active_branch = CASE
        WHEN btrim(active_branch) = '' THEN
            CASE WHEN btrim(base_branch) = '' THEN sqlc.arg(default_branch)::text ELSE base_branch END
        ELSE active_branch
    END
WHERE repo = sqlc.arg(repo)::text
RETURNING base_branch, active_branch;

-- name: SetProjectActiveBranch :one
UPDATE desk_project
SET active_branch = sqlc.arg(active_branch)::text
WHERE repo = sqlc.arg(repo)::text
RETURNING base_branch, active_branch;

-- name: CountOpenTasksByBranch :many
WITH open_items AS MATERIALIZED (
    SELECT i.branch,
           t.id AS task_id,
           t.kind,
           h.task_id AS head_task_id,
           h.current_verdict
    FROM item i
    JOIN task t ON t.id = i.task_id
    LEFT JOIN task_plan_head h ON h.task_id = t.id
    WHERE i.repo = $1
      AND t.kind <> 'group'
      AND t.closed_status IS NULL
)
SELECT o.branch,
       count(*)::integer AS task_count
FROM open_items o
WHERE o.kind <> 'work'
   OR o.head_task_id IS NULL
   OR o.current_verdict IS DISTINCT FROM 'approve'
   OR NOT EXISTS (
       SELECT 1
       FROM part_state_projection psp
       WHERE psp.task_id = o.task_id
         AND psp.active
   )
   OR EXISTS (
       SELECT 1
       FROM part_state_projection psp
       WHERE psp.task_id = o.task_id
         AND psp.active
         AND psp.state <> 'accepted'
   )
   OR EXISTS (
       SELECT 1
       FROM part_state_projection psp
       CROSS JOIN LATERAL unnest(psp.required_checks) AS k
       WHERE psp.task_id = o.task_id
         AND psp.active
         AND NOT COALESCE((
             SELECT co.passed
             FROM check_attempt a
             LEFT JOIN check_outcome co ON co.attempt_id = a.id
             WHERE a.request_id = psp.request_id
               AND a.check_key = k
             ORDER BY a.id DESC
             LIMIT 1
         ), false)
   )
   OR EXISTS (
       SELECT 1
       FROM part_state_projection psp
       CROSS JOIN LATERAL jsonb_each_text(psp.target_branches) AS tb(key, value)
       WHERE psp.task_id = o.task_id
         AND psp.active
         AND NOT EXISTS (
             SELECT 1
             FROM git_proof g
             WHERE g.request_id = psp.request_id
               AND g.repo = tb.key
               AND g.branch = tb.value
               AND g.reviewed_commit = psp.commits ->> tb.key
         )
   )
GROUP BY o.branch;

-- name: ListActiveRunsWithTargetBranch :many
SELECT u.id,
       i.number,
       t.title,
       u.part,
       u.holder,
       u.branch AS run_branch,
       i.branch AS target_branch,
       u.base_sha
FROM work_run u
JOIN item i ON i.task_id = u.task_id
JOIN task t ON t.id = u.task_id
WHERE i.repo = $1
  AND u.ended_at IS NULL
ORDER BY u.id;

-- name: RecordPartRevision :exec
INSERT INTO task_part_revisions AS prev (task_id, floor_rev, last_rev, part_revs)
SELECT i.task_id, i.updated_rev, sqlc.arg(next_rev)::bigint,
       jsonb_build_object(sqlc.arg(part)::text, sqlc.arg(next_rev)::bigint)
FROM item i WHERE i.task_id = sqlc.arg(task_id)::uuid
ON CONFLICT (task_id) DO UPDATE SET
    floor_rev = CASE WHEN prev.last_rev = excluded.floor_rev THEN prev.floor_rev ELSE excluded.floor_rev END,
    last_rev = excluded.last_rev,
    part_revs = CASE WHEN prev.last_rev = excluded.floor_rev THEN prev.part_revs || excluded.part_revs ELSE excluded.part_revs END;

-- name: OnlySiblingPartsChanged :one
SELECT EXISTS (
    SELECT FROM task_part_revisions r
    WHERE r.task_id = sqlc.arg(task_id)::uuid AND r.last_rev = sqlc.arg(item_rev)::bigint
      AND r.floor_rev <= sqlc.arg(rev)::bigint
      AND COALESCE((r.part_revs ->> sqlc.arg(part)::text)::bigint, 0) <= sqlc.arg(rev)::bigint
) AS unchanged;
