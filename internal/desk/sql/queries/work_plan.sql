-- Queries from internal/desk/work_plan.go

-- name: PlanHasPendingReview :one
SELECT EXISTS (
    SELECT 1 FROM current_plan WHERE task_id = $1 AND verdict IS NULL
)::boolean AS has_pending;

-- name: PlanGetNextRevContext :one
SELECT (COALESCE(p.plan_rev, 0) + 1)::int AS next_rev,
       i.repo,
       i.branch,
       (SELECT count(*)::int FROM plan_part x WHERE x.task_id = i.task_id AND x.plan_rev = p.plan_rev) AS prev_part_count,
       i.number
FROM item i
LEFT JOIN current_plan p USING (task_id)
WHERE i.task_id = $1;

-- name: PlanInsert :exec
INSERT INTO plan (task_id, rev, body_ref)
VALUES ($1, $2, $3);

-- name: PlanFindCriterionRevision :one
SELECT
    COALESCE((
        SELECT pc.revision
        FROM approved_plan p
        JOIN part_criterion pc USING (task_id, plan_rev)
        JOIN criterion cr USING (task_id, code, revision)
        LEFT JOIN desk_scope bounds ON (bounds.task_id, bounds.plan_rev, bounds.part) = (pc.task_id, pc.plan_rev, pc.part)
        JOIN plan_part pp ON (pp.task_id, pp.plan_rev, pp.part) = (pc.task_id, pc.plan_rev, pc.part)
        LEFT JOIN submission prev_sub ON prev_sub.request_id = p.request_id
        WHERE p.task_id = sqlc.arg(task_id)::uuid
          AND pc.code = sqlc.arg(code)::text
          AND cr.meaning = sqlc.arg(meaning)::text
          AND COALESCE(cr.source_version_id, 0) = sqlc.arg(source_version_id)::bigint
          AND COALESCE((
              SELECT array_agg(x ORDER BY x)
              FROM jsonb_array_elements_text(
                  CASE WHEN jsonb_typeof(bounds.paths) = 'array' THEN bounds.paths ELSE '[]'::jsonb END
              ) AS x
          ), '{}'::text[]) = COALESCE((
              SELECT array_agg(x ORDER BY x)
              FROM jsonb_array_elements_text(
                  CASE WHEN jsonb_typeof(sqlc.arg(paths)::jsonb) = 'array' THEN sqlc.arg(paths)::jsonb ELSE '[]'::jsonb END
              ) AS x
          ), '{}'::text[])
          AND COALESCE((
              SELECT array_agg(x ORDER BY x)
              FROM jsonb_array_elements_text(
                  CASE WHEN jsonb_typeof((prev_sub.body::jsonb -> (substring(pc.part, 2)::int - 1)) -> 'Depends') = 'array'
                       THEN (prev_sub.body::jsonb -> (substring(pc.part, 2)::int - 1)) -> 'Depends'
                       ELSE '[]'::jsonb END
              ) AS x
          ), '{}'::text[]) = COALESCE((
              SELECT array_agg(x ORDER BY x)
              FROM jsonb_array_elements_text(
                  CASE WHEN jsonb_typeof(sqlc.arg(depends)::jsonb) = 'array' THEN sqlc.arg(depends)::jsonb ELSE '[]'::jsonb END
              ) AS x
          ), '{}'::text[])
          AND COALESCE((
              SELECT array_agg(x ORDER BY x)
              FROM unnest(pp.required_checks) AS x
          ), '{}'::text[]) = COALESCE((
              SELECT array_agg(x ORDER BY x)
              FROM unnest(sqlc.arg(required_checks)::text[]) AS x
          ), '{}'::text[])
    ), 0)::int AS matched_revision,
    COALESCE((
        SELECT max(revision)
        FROM criterion
        WHERE task_id = sqlc.arg(task_id)::uuid
          AND code = sqlc.arg(code)::text
    ), 0)::int AS latest_revision;

-- name: PlanInsertCriterion :exec
INSERT INTO criterion (task_id, code, revision, meaning, source_version_id)
VALUES (
    sqlc.arg(task_id)::uuid,
    sqlc.arg(code)::text,
    sqlc.arg(revision)::int,
    sqlc.arg(meaning)::text,
    NULLIF(sqlc.arg(source_version_id)::bigint, 0)
);

-- name: PlanInsertPart :exec
INSERT INTO plan_part (task_id, plan_rev, part, target_branches, required_checks)
VALUES ($1, $2, $3, $4, $5);

-- name: PlanInsertPartCriterion :exec
INSERT INTO part_criterion (task_id, plan_rev, part, code, revision)
VALUES (
    sqlc.arg(task_id)::uuid,
    sqlc.arg(plan_rev)::int,
    sqlc.arg(part)::text,
    sqlc.arg(part)::text,
    sqlc.arg(revision)::int
);

-- name: PlanInsertReviewRequest :one
INSERT INTO review_request (task_id, plan_rev, reviewer, requested_by, artifact_ref)
VALUES (
    $1,
    $2,
    COALESCE(NULLIF(sqlc.arg(reviewer)::text, ''), 'local'),
    COALESCE(NULLIF(sqlc.arg(requested_by)::text, ''), 'local'),
    $3
)
RETURNING id;

-- name: PlanInsertDeskSpec :exec
INSERT INTO desk_spec (request_id, body)
VALUES ($1, $2);

-- name: PlanInsertDeskOpenSpec :exec
INSERT INTO desk_openspec (request_id, bundle)
VALUES ($1, $2);

-- name: PlanInsertDeskPDF :exec
INSERT INTO desk_pdf (request_id, name, digest, content)
VALUES ($1, $2, $3, $4);

-- name: ListActiveBranchRequiredChecks :many
SELECT
    t.id::text AS task_id,
    i.number,
    i.repo,
    i.branch,
    COALESCE(t.closed_status, w.state, '')::text AS state,
    COALESCE(t.closed_status, '')::text AS closed_status,
    pp.part,
    pp.required_checks
FROM task t
JOIN item i ON i.task_id = t.id
JOIN current_plan p ON p.task_id = t.id
JOIN plan_part pp ON pp.task_id = t.id AND pp.plan_rev = p.plan_rev
LEFT JOIN work_progress w ON w.task_id = t.id
WHERE btrim(i.branch) = sqlc.arg(branch)::text
  AND (sqlc.arg(repo)::text = '' OR btrim(i.repo) = sqlc.arg(repo)::text)
  AND (sqlc.arg(exclude_task_id)::text = '' OR t.id::text <> sqlc.arg(exclude_task_id)::text)
  AND t.closed_status IS NULL
  AND COALESCE(w.state, '') NOT IN ('evidence_complete', 'cancelled', 'superseded', 'closed', 'done', 'merged')
  AND cardinality(pp.required_checks) > 0
ORDER BY i.number, substring(pp.part, 2)::int;
