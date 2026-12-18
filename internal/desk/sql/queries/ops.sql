-- Queries from internal/desk/sync.go, seed.go, notify.go, mcp_context.go, db.go, backup_ops.go, and http.go

-- name: SyncGetLatestLetter :one
SELECT m.id,
       m.external_id,
       (min(m.id) OVER ())::bigint AS root_id
FROM message m
JOIN message_task mt ON mt.message_id = m.id
JOIN letter l ON l.id = m.id
WHERE m.account = sqlc.arg(account)::text
  AND mt.task_id = sqlc.arg(task_id)::uuid
  AND starts_with(m.external_id, sqlc.arg(prefix)::text)
  AND NOT l.private
  AND l.status = 'linked'
ORDER BY m.id DESC
LIMIT 1;

-- name: SyncGetTaskByNumber :one
SELECT i.task_id::text AS task_id, i.repo, wp.state
FROM item i
JOIN work_progress wp USING (task_id)
WHERE i.number = $1;

-- name: SyncGetTaskByID :one
SELECT i.task_id::text AS task_id, i.repo, wp.state
FROM item i
JOIN work_progress wp USING (task_id)
WHERE i.task_id = $1::uuid;

-- name: SeedInsertLocalSourceVersion :one
INSERT INTO source_version (source_id, object_key, revision, digest)
SELECT 'local',
       sqlc.arg(object_key)::text,
       (count(*) + 1)::text,
       sqlc.arg(digest)::text
FROM source_version
WHERE source_id = 'local'
  AND object_key = sqlc.arg(object_key)::text
RETURNING id;

-- name: SeedInsertNote :exec
INSERT INTO note (id, title, body)
VALUES ($1, $2, $3);

-- name: SeedInsertDemoArchitectureLinks :exec
INSERT INTO architecture_link (source_version_id, from_node, relation, to_node, evidence, locator)
VALUES
    ($1, 'Система отчетов', 'содержит', 'Сервис экспорта', 'declaration', 'C1 / C2'),
    ($1, 'Сервис экспорта', 'использует', 'CSV Writer', 'declaration', 'C2 / C3'),
    ($1, 'CSV Writer', 'создает', 'export.csv', 'declaration', 'C3 / C4');

-- name: NotifyGetTaskLabel :one
SELECT i.number, t.title
FROM item i
JOIN task t ON t.id = i.task_id
WHERE i.task_id = $1;

-- name: NotifyGetLetterStatusPrivate :one
SELECT status, private
FROM letter
WHERE id = $1;

-- name: MCPListTasks :many
SELECT t.id::text AS id,
       i.number,
       t.title,
       t.kind,
       COALESCE(w.state, '')::text AS state
FROM task t
JOIN item i ON i.task_id = t.id
LEFT JOIN work_progress w ON w.task_id = t.id
ORDER BY i.number;

-- name: OpsHasDeskMetaTable :one
SELECT (to_regclass('ctx_next.desk_meta') IS NOT NULL)::boolean AS exists;

-- name: OpsHasDeskProjectTable :one
SELECT (to_regclass('ctx_next.desk_project') IS NOT NULL)::boolean AS exists;

-- name: OpsGetScalarBoundProjectRepo :one
SELECT (SELECT repo FROM desk_project) AS repo;

-- name: OpsListPendingGitBranchesBySHA :many
SELECT DISTINCT u.branch
FROM part_progress p
JOIN item i USING (task_id)
JOIN work_progress w USING (task_id)
JOIN work_run u ON u.request_id = p.request_id
WHERE i.repo = $1
  AND i.branch = $2
  AND p.target_branches ->> i.repo = i.branch
  AND p.state = 'accepted'
  AND w.state = 'merge_due'
  AND i.repo = ANY(p.repos_due)
  AND p.commits ->> i.repo = $3;
