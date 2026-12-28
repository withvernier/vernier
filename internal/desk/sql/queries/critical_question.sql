-- Queries from internal/desk/critical.go and internal/desk/question.go

-- name: CriticalGetRequestBaseline :one
SELECT cr.meaning, t.title, r.artifact_ref
FROM current_plan p
JOIN task t ON t.id = p.task_id
JOIN review_request r ON r.id = p.request_id
JOIN current_part a ON a.task_id = p.task_id AND a.plan_rev = p.plan_rev
JOIN part_criterion pc ON pc.task_id = p.task_id AND pc.plan_rev = p.plan_rev AND pc.part = a.part
JOIN criterion cr ON cr.task_id = pc.task_id AND cr.code = pc.code AND cr.revision = pc.revision
WHERE p.task_id = $1
  AND p.plan_rev = $2
  AND a.part = $3
  AND pc.code = a.part
  AND p.verdict = 'approve'
  AND a.state IN ('missing', 'stale', 'resubmit', 'returned')
  AND NOT EXISTS (
      SELECT 1
      FROM critical_gate g
      WHERE g.task_id = p.task_id
        AND g.part = a.part
        AND g.status IN ('pending', 'unauthorized')
  );

-- name: CriticalInsertRequest :exec
INSERT INTO critical_request (letter_id, task_id, plan_rev, part, baseline, change_text, page_sha256)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: CriticalInsertDecisionFromGate :one
INSERT INTO critical_decision (letter_id, actor_id, verdict, reason)
SELECT letter_id, COALESCE(NULLIF(sqlc.arg(actor_id)::text, ''), 'local'), sqlc.arg(verdict)::text, sqlc.arg(reason)::text
FROM critical_gate
WHERE letter_id = sqlc.arg(letter_id)::bigint
  AND task_id = sqlc.arg(task_id)::uuid
  AND plan_rev = sqlc.arg(plan_rev)::int
  AND part = sqlc.arg(part)::text
  AND page_sha256 = sqlc.arg(page_sha256)::text
  AND status = 'pending'
RETURNING letter_id;

-- name: CriticalGetGateStatus :one
SELECT status
FROM critical_gate
WHERE task_id = $1 AND part = $2;

-- name: QuestionGetTaskKind :one
SELECT kind
FROM task
WHERE id::text = $1;

-- name: QuestionInsert :exec
INSERT INTO question (letter_id, plan_rev, options, recommended_option, recommend_reason)
VALUES (
    sqlc.arg(letter_id)::bigint,
    COALESCE((SELECT plan_rev FROM current_plan WHERE task_id = sqlc.arg(task_id)::uuid), 0),
    sqlc.arg(options)::text[],
    sqlc.arg(recommended_option)::text,
    sqlc.arg(recommend_reason)::text
);

-- name: QuestionInsertImpact :exec
INSERT INTO question_impact (letter_id, task_id, option_value, reason)
VALUES ($1, $2::uuid, $3, $4);

-- name: QuestionAnswer :one
UPDATE question q
SET answer = sqlc.arg(answer)::text,
    answered_at = clock_timestamp(),
    answered_by = sqlc.arg(answered_by)::text
FROM message_task mt
LEFT JOIN current_plan p ON p.task_id = mt.task_id
WHERE mt.message_id = q.letter_id
  AND q.letter_id = sqlc.arg(letter_id)::bigint
  AND q.answer IS NULL
  AND q.plan_rev = COALESCE(p.plan_rev, 0)
  AND sqlc.arg(answer)::text = ANY(q.options)
RETURNING mt.task_id::text AS task_id;

-- name: QuestionAnswerFreeText :one
UPDATE question q
SET options = CASE
        WHEN sqlc.arg(answer)::text = ANY(q.options) THEN q.options
        WHEN cardinality(q.options) < 8 THEN array_append(q.options, sqlc.arg(answer)::text)
        WHEN q.options[8] <> q.recommended_option THEN array_append(q.options[1:7], sqlc.arg(answer)::text)
        ELSE array_append(q.options[1:6] || ARRAY[q.options[8]], sqlc.arg(answer)::text)
    END,
    answer = sqlc.arg(answer)::text,
    answered_at = clock_timestamp(),
    answered_by = sqlc.arg(answered_by)::text
FROM message_task mt
LEFT JOIN current_plan p ON p.task_id = mt.task_id
WHERE mt.message_id = q.letter_id
  AND q.letter_id = sqlc.arg(letter_id)::bigint
  AND q.answer IS NULL
  AND q.plan_rev = COALESCE(p.plan_rev, 0)
  AND btrim(sqlc.arg(answer)::text) <> ''
RETURNING mt.task_id::text AS task_id;

-- name: QuestionOverrideAnswer :one
UPDATE question q
SET answer = sqlc.arg(answer)::text,
    answered_at = clock_timestamp(),
    answered_by = sqlc.arg(answered_by)::text
FROM message_task mt
WHERE mt.message_id = q.letter_id
  AND q.letter_id = sqlc.arg(letter_id)::bigint
  AND sqlc.arg(answer)::text = ANY(q.options)
RETURNING mt.task_id::text AS task_id;
