-- IFC taint tracking, lineage propagation, and human endorsement queries
-- Source: internal/desk/taint.go

-- name: TaintGetActiveLineagePeer :one
WITH RECURSIVE
ancestors AS (
    SELECT id, parent_run_id, wave_id
    FROM work_run
    WHERE id = sqlc.arg(run_id)::bigint
    UNION
    SELECT p.id, p.parent_run_id, p.wave_id
    FROM work_run p
    JOIN ancestors a ON p.id = a.parent_run_id
),
descendants AS (
    SELECT id, parent_run_id, wave_id
    FROM work_run
    WHERE id = sqlc.arg(run_id)::bigint
    UNION
    SELECT c.id, c.parent_run_id, c.wave_id
    FROM work_run c
    JOIN descendants d ON c.parent_run_id = d.id
),
wave_peers AS (
    SELECT w.id
    FROM work_run w
    WHERE w.wave_id IS NOT NULL
      AND w.wave_id IN (
          SELECT wave_id FROM ancestors WHERE wave_id IS NOT NULL
          UNION
          SELECT wave_id FROM descendants WHERE wave_id IS NOT NULL
      )
),
lineage_ids AS (
    SELECT id FROM ancestors
    UNION
    SELECT id FROM descendants
    UNION
    SELECT id FROM wave_peers
)
SELECT id, tainted, taint_source, tainted_at, taint_endorsed_at, taint_endorsed_by
FROM work_run
WHERE id IN (SELECT id FROM lineage_ids)
  AND id <> sqlc.arg(run_id)::bigint
  AND tainted = true
  AND (
      taint_endorsed_at IS NULL
      OR taint_endorsed_by = ''
      OR (tainted_at IS NOT NULL AND taint_endorsed_at < tainted_at)
  )
ORDER BY tainted_at DESC NULLS LAST, id DESC
LIMIT 1;

-- name: TaintGetActiveRunStateByTask :one
SELECT tainted, taint_source, tainted_at, taint_endorsed_at, taint_endorsed_by
FROM work_run
WHERE id = $1
  AND task_id = $2
  AND ended_at IS NULL;

-- name: TaintGetActiveRunState :one
SELECT tainted, taint_source, tainted_at, taint_endorsed_at, taint_endorsed_by
FROM work_run
WHERE id = $1
  AND ended_at IS NULL;

-- name: TaintGetActiveUnendorsedByTask :one
SELECT tainted, taint_source, tainted_at, taint_endorsed_at, taint_endorsed_by
FROM work_run
WHERE task_id = $1
  AND ended_at IS NULL
  AND tainted = true
  AND (
      taint_endorsed_at IS NULL
      OR taint_endorsed_by = ''
      OR (tainted_at IS NOT NULL AND taint_endorsed_at < tainted_at)
  )
ORDER BY id DESC
LIMIT 1;

-- name: TaintGetAnyActiveUnendorsed :one
SELECT tainted, taint_source, tainted_at, taint_endorsed_at, taint_endorsed_by
FROM work_run
WHERE ended_at IS NULL
  AND tainted = true
  AND (
      taint_endorsed_at IS NULL
      OR taint_endorsed_by = ''
      OR (tainted_at IS NOT NULL AND taint_endorsed_at < tainted_at)
  )
ORDER BY id DESC
LIMIT 1;

-- name: TaintVerifyActiveRun :one
SELECT id
FROM work_run
WHERE id = $1
  AND task_id = $2
  AND ended_at IS NULL;

-- name: TaintMarkRun :one
UPDATE work_run
SET tainted = true,
    taint_source = $3,
    tainted_at = clock_timestamp(),
    taint_endorsed_at = NULL,
    taint_endorsed_by = ''
WHERE id = $1
  AND task_id = $2
  AND ended_at IS NULL
RETURNING id, parent_run_id;

-- name: TaintPropagateToAncestors :exec
WITH RECURSIVE ancestors AS (
    SELECT id, parent_run_id
    FROM work_run
    WHERE id = sqlc.arg(parent_run_id)::bigint
    UNION ALL
    SELECT p.id, p.parent_run_id
    FROM work_run p
    JOIN ancestors a ON p.id = a.parent_run_id
)
UPDATE work_run
SET tainted = true,
    taint_source = sqlc.arg(taint_source)::text,
    tainted_at = clock_timestamp(),
    taint_endorsed_at = NULL,
    taint_endorsed_by = ''
WHERE id IN (SELECT id FROM ancestors)
  AND ended_at IS NULL;

-- name: TaintEndorseRun :one
UPDATE work_run
SET taint_endorsed_at = clock_timestamp(),
    taint_endorsed_by = $3
WHERE id = $1
  AND task_id = $2
  AND ended_at IS NULL
  AND tainted = true
RETURNING id;

-- name: TaintActiveRunExists :one
SELECT EXISTS(
    SELECT 1
    FROM work_run
    WHERE id = $1
      AND task_id = $2
      AND ended_at IS NULL
)::boolean AS exists;
