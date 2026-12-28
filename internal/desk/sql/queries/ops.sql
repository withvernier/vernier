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
SELECT i.task_id::text AS task_id,
       i.repo,
       CASE
           WHEN h.task_id IS NULL THEN 'needs_plan'
           WHEN h.current_verdict IS DISTINCT FROM 'approve' THEN 'plan_' || COALESCE(h.current_verdict, 'review')
           WHEN NOT EXISTS (
               SELECT 1
               FROM part_state_projection psp
               WHERE psp.task_id = t.id
                 AND psp.active
           ) OR EXISTS (
               SELECT 1
               FROM part_state_projection psp
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND psp.state <> 'accepted'
           ) THEN 'results_due'
           WHEN EXISTS (
               SELECT 1
               FROM part_state_projection psp
               CROSS JOIN LATERAL unnest(psp.required_checks) AS k
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND NOT COALESCE((
                     SELECT o.passed
                     FROM check_attempt a
                     LEFT JOIN check_outcome o ON o.attempt_id = a.id
                     WHERE a.request_id = psp.request_id
                       AND a.check_key = k
                     ORDER BY a.id DESC
                     LIMIT 1
                 ), false)
           ) THEN 'checks_due'
           WHEN EXISTS (
               SELECT 1
               FROM part_state_projection psp
               CROSS JOIN LATERAL jsonb_each_text(psp.target_branches) AS tb(key, value)
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND NOT EXISTS (
                     SELECT 1
                     FROM git_proof g
                     WHERE g.request_id = psp.request_id
                       AND g.repo = tb.key
                       AND g.branch = tb.value
                       AND g.reviewed_commit = psp.commits ->> tb.key
                 )
           ) THEN 'merge_due'
           ELSE 'evidence_complete'
       END::text AS state
FROM item i
JOIN task t ON t.id = i.task_id
LEFT JOIN task_plan_head h ON h.task_id = t.id
WHERE i.number = $1
  AND t.kind = 'work';

-- name: SyncGetTaskByID :one
SELECT i.task_id::text AS task_id,
       i.repo,
       CASE
           WHEN h.task_id IS NULL THEN 'needs_plan'
           WHEN h.current_verdict IS DISTINCT FROM 'approve' THEN 'plan_' || COALESCE(h.current_verdict, 'review')
           WHEN NOT EXISTS (
               SELECT 1
               FROM part_state_projection psp
               WHERE psp.task_id = t.id
                 AND psp.active
           ) OR EXISTS (
               SELECT 1
               FROM part_state_projection psp
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND psp.state <> 'accepted'
           ) THEN 'results_due'
           WHEN EXISTS (
               SELECT 1
               FROM part_state_projection psp
               CROSS JOIN LATERAL unnest(psp.required_checks) AS k
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND NOT COALESCE((
                     SELECT o.passed
                     FROM check_attempt a
                     LEFT JOIN check_outcome o ON o.attempt_id = a.id
                     WHERE a.request_id = psp.request_id
                       AND a.check_key = k
                     ORDER BY a.id DESC
                     LIMIT 1
                 ), false)
           ) THEN 'checks_due'
           WHEN EXISTS (
               SELECT 1
               FROM part_state_projection psp
               CROSS JOIN LATERAL jsonb_each_text(psp.target_branches) AS tb(key, value)
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND NOT EXISTS (
                     SELECT 1
                     FROM git_proof g
                     WHERE g.request_id = psp.request_id
                       AND g.repo = tb.key
                       AND g.branch = tb.value
                       AND g.reviewed_commit = psp.commits ->> tb.key
                 )
           ) THEN 'merge_due'
           ELSE 'evidence_complete'
       END::text AS state
FROM item i
JOIN task t ON t.id = i.task_id
LEFT JOIN task_plan_head h ON h.task_id = t.id
WHERE i.task_id = $1::uuid
  AND t.kind = 'work';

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
       CASE
           WHEN t.kind <> 'work' THEN ''
           WHEN h.task_id IS NULL THEN 'needs_plan'
           WHEN h.current_verdict IS DISTINCT FROM 'approve' THEN 'plan_' || COALESCE(h.current_verdict, 'review')
           WHEN NOT EXISTS (
               SELECT 1
               FROM part_state_projection psp
               WHERE psp.task_id = t.id
                 AND psp.active
           ) OR EXISTS (
               SELECT 1
               FROM part_state_projection psp
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND psp.state <> 'accepted'
           ) THEN 'results_due'
           WHEN EXISTS (
               SELECT 1
               FROM part_state_projection psp
               CROSS JOIN LATERAL unnest(psp.required_checks) AS k
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND NOT COALESCE((
                     SELECT o.passed
                     FROM check_attempt a
                     LEFT JOIN check_outcome o ON o.attempt_id = a.id
                     WHERE a.request_id = psp.request_id
                       AND a.check_key = k
                     ORDER BY a.id DESC
                     LIMIT 1
                 ), false)
           ) THEN 'checks_due'
           WHEN EXISTS (
               SELECT 1
               FROM part_state_projection psp
               CROSS JOIN LATERAL jsonb_each_text(psp.target_branches) AS tb(key, value)
               WHERE psp.task_id = t.id
                 AND psp.active
                 AND NOT EXISTS (
                     SELECT 1
                     FROM git_proof g
                     WHERE g.request_id = psp.request_id
                       AND g.repo = tb.key
                       AND g.branch = tb.value
                       AND g.reviewed_commit = psp.commits ->> tb.key
                 )
           ) THEN 'merge_due'
           ELSE 'evidence_complete'
       END::text AS state
FROM task t
JOIN item i ON i.task_id = t.id
LEFT JOIN task_plan_head h ON h.task_id = t.id
ORDER BY i.number;

-- name: OpsHasDeskMetaTable :one
SELECT (to_regclass('ctx_next.desk_meta') IS NOT NULL)::boolean AS exists;

-- name: OpsHasDeskProjectTable :one
SELECT (to_regclass('ctx_next.desk_project') IS NOT NULL)::boolean AS exists;

-- name: OpsGetScalarBoundProjectRepo :one
SELECT (SELECT repo FROM desk_project) AS repo;

-- name: OpsListPendingGitBranchesBySHA :many
WITH candidates AS MATERIALIZED (
    SELECT psp.task_id, psp.request_id
    FROM item i
    JOIN task t ON t.id = i.task_id
    JOIN task_plan_head h ON h.task_id = t.id
    JOIN part_state_projection psp ON psp.task_id = t.id
    WHERE i.repo = $1
      AND i.branch = $2
      AND t.kind = 'work'
      AND h.current_verdict = 'approve'
      AND psp.active
      AND psp.state = 'accepted'
      AND psp.request_id IS NOT NULL
      AND psp.target_branches ->> i.repo = i.branch
      AND psp.commits ->> i.repo = $3
      AND NOT EXISTS (
          SELECT 1
          FROM git_proof g
          WHERE g.request_id = psp.request_id
            AND g.repo = i.repo
            AND g.branch = i.branch
            AND g.reviewed_commit = psp.commits ->> i.repo
      )
)
SELECT DISTINCT u.branch
FROM candidates c
JOIN work_run u ON u.request_id = c.request_id
WHERE NOT EXISTS (
        SELECT 1
        FROM part_state_projection other_p
        WHERE other_p.task_id = c.task_id
          AND other_p.active
          AND other_p.state <> 'accepted'
      )
  AND NOT EXISTS (
        SELECT 1
        FROM part_state_projection other_p
        CROSS JOIN LATERAL unnest(other_p.required_checks) AS k
        WHERE other_p.task_id = c.task_id
          AND other_p.active
          AND NOT COALESCE((
              SELECT o.passed
              FROM check_attempt a
              LEFT JOIN check_outcome o ON o.attempt_id = a.id
              WHERE a.request_id = other_p.request_id
                AND a.check_key = k
              ORDER BY a.id DESC
              LIMIT 1
          ), false)
      );
