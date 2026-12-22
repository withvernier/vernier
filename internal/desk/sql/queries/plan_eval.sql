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
