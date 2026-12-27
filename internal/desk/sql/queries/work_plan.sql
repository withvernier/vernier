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
WITH candidates AS MATERIALIZED (
    SELECT
        t.id AS task_id,
        t.kind,
        t.closed_status,
        i.number,
        i.repo,
        i.branch,
        h.current_plan_rev AS plan_rev,
        h.current_verdict AS verdict
    FROM item i
    JOIN task t ON t.id = i.task_id
    JOIN task_plan_head h ON h.task_id = t.id
    WHERE btrim(i.branch) = sqlc.arg(branch)::text
      AND (sqlc.arg(repo)::text = '' OR btrim(i.repo) = sqlc.arg(repo)::text)
      AND (sqlc.arg(exclude_task_id)::text = '' OR t.id::text <> sqlc.arg(exclude_task_id)::text)
      AND t.closed_status IS NULL
      AND EXISTS (
          SELECT 1
          FROM plan_part pp
          WHERE pp.task_id = t.id
            AND pp.plan_rev = h.current_plan_rev
            AND cardinality(pp.required_checks) > 0
      )
),
scored AS MATERIALIZED (
    SELECT
        c.task_id,
        c.number,
        c.repo,
        c.branch,
        c.plan_rev,
        c.closed_status,
        CASE
            WHEN c.kind <> 'work' THEN ''
            WHEN c.verdict IS DISTINCT FROM 'approve' THEN 'plan_' || COALESCE(c.verdict, 'review')
            WHEN NOT EXISTS (
                SELECT 1
                FROM part_state_projection psp
                WHERE psp.task_id = c.task_id
                  AND psp.active
            ) OR EXISTS (
                SELECT 1
                FROM part_state_projection psp
                WHERE psp.task_id = c.task_id
                  AND psp.active
                  AND psp.state <> 'accepted'
            ) THEN 'results_due'
            WHEN EXISTS (
                SELECT 1
                FROM part_state_projection psp
                CROSS JOIN LATERAL unnest(psp.required_checks) AS k
                WHERE psp.task_id = c.task_id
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
                WHERE psp.task_id = c.task_id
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
    FROM candidates c
)
SELECT
    s.task_id::text AS task_id,
    s.number,
    s.repo,
    s.branch,
    COALESCE(s.closed_status, s.state, '')::text AS state,
    COALESCE(s.closed_status, '')::text AS closed_status,
    pp.part,
    pp.required_checks
FROM scored s
JOIN plan_part pp ON pp.task_id = s.task_id AND pp.plan_rev = s.plan_rev
WHERE s.state NOT IN ('evidence_complete', 'cancelled', 'superseded', 'closed', 'done', 'merged')
  AND cardinality(pp.required_checks) > 0
ORDER BY s.number, substring(pp.part, 2)::int;
