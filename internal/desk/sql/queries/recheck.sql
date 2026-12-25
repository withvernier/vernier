-- Queries from internal/desk/recheck.go

-- name: RecheckWorkTaskExists :one
SELECT EXISTS (
    SELECT 1 FROM task WHERE id = CASE WHEN sqlc.arg(id)::text ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN sqlc.arg(id)::text::uuid END AND kind = 'work'
)::boolean AS exists;

-- name: RecheckApprovedPlanExists :one
SELECT EXISTS (
    SELECT 1 FROM approved_plan WHERE task_id = $1
)::boolean AS exists;

-- name: RecheckListApprovedPlanInputs :many
SELECT pi.input_task_id::text AS task_id, pi.input_part AS part
FROM approved_plan p
JOIN plan_input pi ON pi.task_id = p.task_id AND pi.plan_rev = p.plan_rev
WHERE p.task_id = $1 AND pi.part = $2
ORDER BY pi.input_task_id, pi.input_part;

-- name: RecheckInsertPlanInput :exec
INSERT INTO plan_input (task_id, plan_rev, part, input_task_id, input_part)
VALUES ($1, $2, $3, $4, $5);

-- name: RecheckListApprovedReviewRequests :many
SELECT task_id::text AS task_id, COALESCE(part, '')::text AS part
FROM review_request
WHERE id = ANY(sqlc.arg(request_ids)::bigint[])
ORDER BY id;

-- name: RecheckGetInputCheckView :one
SELECT task_id::text AS task_id,
       plan_rev,
       part,
       input_set_digest,
       is_latest,
       inputs
FROM input_check_view
WHERE id = $1;

-- name: RecheckGetApprovedPlanRev :one
SELECT plan_rev
FROM approved_plan
WHERE task_id = $1;

-- name: RecheckInsertInputCheckOutcome :exec
INSERT INTO input_check_outcome (check_id, actor_id, passed, evidence_ref)
VALUES ($1, COALESCE(NULLIF(sqlc.arg(actor_id)::text, ''), 'local'), $2, $3);

-- name: RecheckGetCurrentPartRequestID :one
SELECT COALESCE(request_id, 0)::bigint AS request_id
FROM current_part
WHERE task_id = $1 AND plan_rev = $2 AND part = $3;

-- name: RecheckListApprovedPlanParts :many
SELECT DISTINCT part
FROM approved_plan p
JOIN plan_part pp USING (task_id, plan_rev)
WHERE p.task_id = $1
ORDER BY part;
