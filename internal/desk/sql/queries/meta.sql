-- name: GetDeskMeta :one
SELECT schema_version, rev FROM desk_meta;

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

-- name: GetProjectBranches :one
SELECT base_branch, active_branch
FROM desk_project
WHERE repo = $1;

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
SELECT i.branch,
       count(*)::integer AS task_count
FROM item i
JOIN task t ON t.id = i.task_id
LEFT JOIN work_progress w ON w.task_id = t.id
WHERE i.repo = $1
  AND t.kind <> 'group'
  AND t.closed_status IS NULL
  AND coalesce(w.state, '') <> 'evidence_complete'
GROUP BY i.branch;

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
