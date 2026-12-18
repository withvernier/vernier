-- Queries from internal/desk/recheck_eval.go (and shared check_attempt/check_outcome inserts)

-- name: RecheckListPartInputSnapshots :many
SELECT pi.input_task_id::text AS task_id,
       ('VRN-' || ii.number)::text AS task_key,
       it.title,
       pi.input_part AS part,
       COALESCE(aiv.request_id, 0)::bigint AS request_id,
       COALESCE(aiv.version, 0)::int AS version,
       COALESCE(aiv.criterion_rev, 0)::int AS criterion_rev,
       COALESCE(aiv.artifact_ref, '')::text AS artifact_ref,
       ''::text AS contract_sha
FROM plan_input pi
JOIN task it ON it.id = pi.input_task_id
JOIN item ii ON ii.task_id = pi.input_task_id
LEFT JOIN accepted_input_version aiv
    ON aiv.task_id = pi.input_task_id AND aiv.part = pi.input_part
WHERE pi.task_id = $1 AND pi.plan_rev = $2 AND pi.part = $3
ORDER BY pi.input_task_id, pi.input_part;

-- name: RecheckGetLatestInputCheck :one
SELECT id, input_set_digest, inputs
FROM input_check
WHERE task_id = $1 AND plan_rev = $2 AND part = $3
ORDER BY id DESC
LIMIT 1;

-- name: RecheckInsertInputCheck :one
INSERT INTO input_check (task_id, plan_rev, part, input_set_digest, inputs)
VALUES ($1, $2, $3, $4, $5::jsonb)
ON CONFLICT (task_id, plan_rev, part, input_set_digest) DO NOTHING
RETURNING id;

-- name: RecheckGetInputCheckIDByDigest :one
SELECT id
FROM input_check
WHERE task_id = $1 AND plan_rev = $2 AND part = $3 AND input_set_digest = $4;

-- name: RecheckInsertCheckAttempt :exec
INSERT INTO check_attempt (request_id, check_key)
VALUES ($1, $2);

-- name: RecheckGetInputCheckResult :one
SELECT COALESCE(passed, false)::boolean AS passed,
       COALESCE(evidence_ref, '')::text AS evidence_ref
FROM input_check_view
WHERE id = $1;

-- name: RecheckIsLatestCheckAttemptPassed :one
SELECT COALESCE((
    SELECT o.passed
    FROM check_attempt a
    LEFT JOIN check_outcome o ON o.attempt_id = a.id
    WHERE a.request_id = $1 AND a.check_key = $2
    ORDER BY a.id DESC
    LIMIT 1
), false)::boolean AS passed;

-- name: RecheckListTaskInputTargets :many
SELECT DISTINCT p.plan_rev, pi.part
FROM approved_plan p
JOIN plan_input pi ON pi.task_id = p.task_id AND pi.plan_rev = p.plan_rev
WHERE p.task_id = $1
ORDER BY pi.part;

-- name: RecheckListDependentInputTargets :many
SELECT DISTINCT p.task_id::text AS task_id, p.plan_rev, pi.part
FROM approved_plan p
JOIN plan_input pi ON pi.task_id = p.task_id AND pi.plan_rev = p.plan_rev
WHERE pi.input_task_id = $1 AND pi.input_part = $2
ORDER BY p.task_id::text, pi.part;

-- name: RecheckGetLatestCheckAttempt :one
SELECT a.id, (o.attempt_id IS NOT NULL)::boolean AS has_outcome
FROM check_attempt a
LEFT JOIN check_outcome o ON o.attempt_id = a.id
WHERE a.request_id = $1 AND a.check_key = $2
ORDER BY a.id DESC
LIMIT 1;

-- name: EvalInsertCheckAttempt :one
INSERT INTO check_attempt (request_id, check_key)
VALUES ($1, $2)
RETURNING id;

-- name: EvalInsertCheckOutcome :exec
INSERT INTO check_outcome (attempt_id, passed, evidence_ref)
VALUES ($1, $2, $3);
