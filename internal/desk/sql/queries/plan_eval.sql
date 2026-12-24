-- Queries from internal/desk/spec.go, impact.go, candidate.go, plan_check.go, and plan_diff.go

-- name: SpecGetDeskPDFContent :one
SELECT content
FROM desk_pdf
WHERE request_id = $1 AND name = $2;

-- name: ImpactHasSpecOrPDFChanged :one
SELECT EXISTS (
    SELECT 1
    FROM approved_plan p
    LEFT JOIN desk_spec s USING (request_id)
    LEFT JOIN desk_openspec o USING (request_id)
    WHERE p.task_id = sqlc.arg(task_id)::uuid AND (
        COALESCE(s.body, '') <> sqlc.arg(spec_body)::text
        OR (o.request_id IS NOT NULL) <> sqlc.arg(has_openspec)::boolean
        OR COALESCE((
            SELECT jsonb_object_agg(name, digest)
            FROM desk_pdf
            WHERE request_id = p.request_id
        ), '{}'::jsonb) <> sqlc.arg(pdf_digests)::jsonb
    )
)::boolean AS changed;

-- name: CandidateListPendingParts :many
SELECT i.task_id::text AS task_id,
       i.number,
       a.part,
       a.state,
       (a.commits ->> i.repo)::text AS sha,
       COALESCE(b.paths, '[]'::jsonb) AS paths
FROM item i
JOIN task t ON t.id = i.task_id
JOIN current_plan p USING (task_id)
JOIN part_progress a USING (task_id, plan_rev)
LEFT JOIN desk_scope b USING (task_id, plan_rev, part)
WHERE i.repo = $1
  AND i.branch = $2
  AND t.closed_status IS NULL
  AND a.target_branches ->> i.repo = $2
  AND p.verdict = 'approve'
  AND i.repo = ANY(a.repos_due)
  AND a.state IN ('review', 'accepted')
  AND a.commits ->> i.repo IS NOT NULL
ORDER BY i.number, a.part;

-- name: PlanCheckGetPendingSubmission :one
SELECT s.body,
       COALESCE(o.bundle, '{}'::jsonb) AS bundle,
       i.branch
FROM current_plan p
JOIN item i USING (task_id)
JOIN review_request r ON r.id = p.request_id
JOIN submission s ON s.request_id = r.id
LEFT JOIN desk_openspec o ON o.request_id = r.id
WHERE i.repo = $1
  AND r.id = $2
  AND r.plan_rev = $3
  AND r.artifact_ref = $4
  AND r.part IS NULL
  AND p.verdict IS NULL;

-- name: PlanDiffGetConsecutiveBundles :one
SELECT prev.plan_rev AS from_rev,
       cur.plan_rev AS to_rev,
       base.bundle AS base_bundle,
       updated.bundle AS updated_bundle
FROM review_request cur
JOIN item i ON i.task_id = cur.task_id AND i.repo = $2
JOIN review_request prev ON prev.task_id = cur.task_id AND prev.plan_rev = cur.plan_rev - 1 AND prev.part IS NULL
JOIN desk_openspec base ON base.request_id = prev.id
JOIN desk_openspec updated ON updated.request_id = cur.id
WHERE cur.id = $1 AND cur.part IS NULL;

-- name: IntentHistoryListSamples :many
-- Bound the plan-part set before reading its observations. Plan request IDs
-- order samples by presentation, including returned and superseded plans.
WITH samples AS MATERIALIZED (
    SELECT p.task_id, p.plan_rev, p.part, p.required_checks, r.id AS plan_request_id,
           i.repo, (COALESCE(NULLIF(sqlc.arg(task_prefix)::text, ''), 'VRN') || '-' || i.number)::text AS task_key
    FROM item i
    JOIN plan_part p USING (task_id)
    JOIN review_request r USING (task_id, plan_rev)
    WHERE i.repo = sqlc.arg(repo)::text AND i.repo <> ''
      AND p.target_branches ? i.repo
      AND r.part IS NULL
      AND i.task_id IS DISTINCT FROM NULLIF(sqlc.arg(exclude_task_id)::text, '')::uuid
      AND EXISTS (SELECT FROM desk_project WHERE repo = sqlc.arg(project_key)::text)
    ORDER BY r.id DESC, p.part
    LIMIT LEAST(GREATEST(sqlc.arg(row_limit)::int, 0), 200)
), runs AS (
    SELECT u.id, u.task_id, u.plan_rev, u.part
    FROM samples s
    JOIN work_run u USING (task_id, plan_rev, part)
    WHERE u.parent_run_id IS NULL AND u.session_mode IN ('standard', 'pair')
), results AS (
    SELECT r.id, r.task_id, r.plan_rev, r.part, d.verdict
    FROM samples s
    JOIN review_request r USING (task_id, plan_rev, part)
    LEFT JOIN decision d ON d.request_id = r.id
    WHERE r.commits ? s.repo
), failed_checks AS (
    -- Repeated attempts and mirrored result evidence count once per key.
    SELECT u.task_id, u.plan_rev, u.part, o.check_key
    FROM runs u JOIN run_check_outcome o ON o.run_id = u.id
    WHERE (o.task_id, o.plan_rev, o.part) = (u.task_id, u.plan_rev, u.part)
      AND o.source = 'evaluate' AND NOT o.passed
    UNION
    SELECT r.task_id, r.plan_rev, r.part, a.check_key
    FROM results r
    JOIN check_attempt a ON a.request_id = r.id
    JOIN check_outcome o ON o.attempt_id = a.id
    WHERE NOT o.passed
    UNION
    SELECT r.task_id, r.plan_rev, r.part, e.scenario
    FROM results r JOIN review_scenario_evidence e ON e.request_id = r.id
    WHERE e.status = 'failed'
)
SELECT s.task_id::text AS task_id,
       s.plan_rev,
       s.part,
       COALESCE(prev.plan_rev, 0)::int AS previous_plan_rev,
       COALESCE(pd.verdict, '')::text AS plan_verdict,
       ARRAY(
           SELECT DISTINCT p.value #>> '{}' AS path
           FROM jsonb_array_elements(CASE WHEN jsonb_typeof(cur_scope.paths) = 'array'
                                         THEN cur_scope.paths END) AS p(value)
           WHERE jsonb_typeof(p.value) = 'string'
           ORDER BY path
       )::text[] AS planned_paths,
       ARRAY(
           SELECT DISTINCT p.value #>> '{}' AS path
           FROM jsonb_array_elements(CASE WHEN jsonb_typeof(cur_scope.paths) = 'array'
                                         THEN cur_scope.paths END) AS p(value)
           WHERE prev.id IS NOT NULL AND jsonb_typeof(p.value) = 'string'
             AND (prev_part.task_id IS NULL OR (
                 jsonb_typeof(prev_scope.paths) = 'array' AND NOT prev_scope.paths @> jsonb_build_array(p.value)
             ))
           ORDER BY path
       )::text[] AS added_paths,
       (SELECT count(DISTINCT key) FROM unnest(s.required_checks) AS key)::bigint AS required_check_count,
       run_totals.primary_run_count::bigint AS primary_run_count,
       run_totals.telemetry_run_count::bigint AS telemetry_run_count,
       run_totals.tokens_in::bigint AS tokens_in,
       run_totals.tokens_out::bigint AS tokens_out,
       run_totals.duration_ms::bigint AS duration_ms,
       result_totals.result_count::bigint AS result_count,
       result_totals.result_approvals::bigint AS result_approvals,
       result_totals.result_returns::bigint AS result_returns,
       (
           SELECT count(*) FROM failed_checks f
           WHERE (f.task_id, f.plan_rev, f.part) = (s.task_id, s.plan_rev, s.part)
       )::bigint AS evaluator_failure_count,
       (
           SELECT count(*)
           FROM runs u JOIN agent_friction_report f ON f.run_id = u.id
           WHERE (u.task_id, u.plan_rev, u.part) = (s.task_id, s.plan_rev, s.part)
             AND f.project_key = sqlc.arg(project_key)::text
             AND f.task_key = s.task_key AND f.part_key = s.part
             AND f.corroboration_status = 'corroborated' AND f.category <> 'none'
             AND EXISTS (
                 SELECT FROM harness_event e
                 WHERE e.project_key = f.project_key AND e.run_id = f.run_id
                   AND e.task_key = f.task_key AND e.part_key = f.part_key
                   AND f.corroborating_event_ids @> jsonb_build_array(e.id)
             )
       )::bigint AS corroborated_friction_count
FROM samples s
LEFT JOIN decision pd ON pd.request_id = s.plan_request_id
LEFT JOIN review_request prev
  ON (prev.task_id, prev.plan_rev) = (s.task_id, s.plan_rev - 1) AND prev.part IS NULL
LEFT JOIN plan_part prev_part
  ON (prev_part.task_id, prev_part.plan_rev, prev_part.part) = (s.task_id, prev.plan_rev, s.part)
LEFT JOIN desk_scope cur_scope
  ON (cur_scope.task_id, cur_scope.plan_rev, cur_scope.part) = (s.task_id, s.plan_rev, s.part)
LEFT JOIN desk_scope prev_scope
  ON (prev_scope.task_id, prev_scope.plan_rev, prev_scope.part) =
     (prev_part.task_id, prev_part.plan_rev, prev_part.part)
  AND prev_part.target_branches ? s.repo
CROSS JOIN LATERAL (
    SELECT count(*) AS primary_run_count,
           count(t.id) AS telemetry_run_count,
           COALESCE(sum(t.tokens_in), 0)::bigint AS tokens_in,
           COALESCE(sum(t.tokens_out), 0)::bigint AS tokens_out,
           COALESCE(sum(t.duration_ms), 0)::bigint AS duration_ms
    FROM runs u
    LEFT JOIN LATERAL (
        SELECT t.id, t.tokens_in, t.tokens_out, t.duration_ms
        FROM run_telemetry t
        WHERE t.run_id = u.id AND t.part = s.part
          AND t.task_id IN (s.task_id::text, s.task_key)
          AND t.actor_kind IN ('worker', 'manual')
        ORDER BY t.created_at DESC, t.id DESC
        LIMIT 1
    ) t ON true
    WHERE (u.task_id, u.plan_rev, u.part) = (s.task_id, s.plan_rev, s.part)
) run_totals
CROSS JOIN LATERAL (
    SELECT count(*) AS result_count,
           count(*) FILTER (WHERE verdict = 'approve') AS result_approvals,
           count(*) FILTER (WHERE verdict = 'return') AS result_returns
    FROM results r
    WHERE (r.task_id, r.plan_rev, r.part) = (s.task_id, s.plan_rev, s.part)
) result_totals
ORDER BY s.plan_request_id DESC, s.part;
