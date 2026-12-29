-- Queries from internal/desk/work_apply.go

-- name: WorkGetLetterPrivate :one
SELECT private
FROM letter
WHERE id = $1;

-- name: WorkGetTaskForCloseByNumber :one
SELECT t.id::text AS id,
       i.number,
       t.kind,
       COALESCE((SELECT w.state FROM work_progress w WHERE w.task_id = t.id), '')::text AS work_state,
       COALESCE(t.closed_status, '')::text AS closed_status
FROM task t
JOIN item i ON i.task_id = t.id
WHERE i.number = $1;

-- name: WorkLockTaskForCloseByNumber :one
SELECT t.id::text AS id,
       i.number,
       t.kind,
       COALESCE((SELECT w.state FROM work_progress w WHERE w.task_id = t.id), '')::text AS work_state,
       COALESCE(t.closed_status, '')::text AS closed_status
FROM task t
JOIN item i ON i.task_id = t.id
WHERE i.number = $1
FOR NO KEY UPDATE OF t;

-- name: WorkGetTaskForCloseByID :one
SELECT t.id::text AS id,
       i.number,
       t.kind,
       COALESCE((SELECT w.state FROM work_progress w WHERE w.task_id = t.id), '')::text AS work_state,
       COALESCE(t.closed_status, '')::text AS closed_status
FROM task t
JOIN item i ON i.task_id = t.id
WHERE t.id = CASE WHEN sqlc.arg(id)::text ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN sqlc.arg(id)::text::uuid END;

-- name: WorkLockTaskForCloseByID :one
SELECT t.id::text AS id,
       i.number,
       t.kind,
       COALESCE((SELECT w.state FROM work_progress w WHERE w.task_id = t.id), '')::text AS work_state,
       COALESCE(t.closed_status, '')::text AS closed_status
FROM task t
JOIN item i ON i.task_id = t.id
WHERE t.id = CASE WHEN sqlc.arg(id)::text ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN sqlc.arg(id)::text::uuid END
FOR NO KEY UPDATE OF t;

-- name: WorkCountActiveRunsForTask :one
SELECT count(*) AS active_runs
FROM work_run
WHERE task_id = $1
  AND ended_at IS NULL;

-- name: WorkCountOpenChildrenForGroup :one
WITH RECURSIVE descendants AS (
    SELECT t.id, t.kind, t.closed_status
    FROM task t
    WHERE t.parent_id = sqlc.arg(task_id)::uuid
    UNION ALL
    SELECT c.id, c.kind, c.closed_status
    FROM task c
    JOIN descendants d ON c.parent_id = d.id
)
SELECT count(*) AS open_children
FROM descendants d
WHERE d.closed_status IS NULL
  AND (
    d.kind <> 'work'
    OR COALESCE((SELECT w.state FROM work_progress w WHERE w.task_id = d.id), '') <> 'evidence_complete'
  );

-- name: WorkCloseTask :exec
UPDATE task
SET closed_status = sqlc.arg(closed_status)::text,
    closed_reason = NULLIF(sqlc.arg(closed_reason)::text, ''),
    superseded_by_task = NULLIF(sqlc.arg(superseded_by_task)::text, ''),
    closed_at = now()
WHERE id = sqlc.arg(task_id)::uuid;
