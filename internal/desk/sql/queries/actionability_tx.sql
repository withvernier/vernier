-- Queries for Actionability and Transaction domains (R5).

-- name: LockCoordinatorSettingsForShare :one
SELECT id
FROM coordinator_settings
WHERE id = 1
FOR SHARE;

-- name: InsertCriticalDecisionOrigin :exec
INSERT INTO critical_decision_origin (letter_id, origin)
VALUES (sqlc.arg(letter_id), sqlc.arg(origin));

-- name: InsertDecisionOrigin :exec
INSERT INTO decision_origin (request_id, origin)
VALUES (sqlc.arg(request_id), sqlc.arg(origin));

-- name: LoadTaskActionability :many
WITH viewer AS (
    SELECT EXISTS (
        SELECT FROM project_member pm JOIN actor a ON a.id = pm.actor_id
        WHERE pm.actor_id = sqlc.arg(viewer)::text AND pm.role IN ('admin', 'maintainer')
          AND a.kind = 'human' AND a.disabled_at IS NULL
    ) AS shared_reviewer
)
SELECT t.id::text AS task_id,
       i.number,
       t.title,
       i.repo,
       COALESCE(t.closed_status, '')::text AS lifecycle,
       w.state,
       t.owner_id,
       COALESCE(CASE WHEN owner.disabled_at IS NOT NULL THEN 'disabled' ELSE owner.kind END, '')::text AS owner_kind,
       COALESCE(plan_inbox.reviewer, plan_request.reviewer, '')::text AS plan_reviewer_id,
       COALESCE(CASE WHEN plan_actor.disabled_at IS NOT NULL THEN 'disabled' ELSE plan_actor.kind END, '')::text AS plan_reviewer_kind,
       COALESCE(plan_origin.origin, '')::text AS plan_decision_origin,
       viewer.shared_reviewer,
       COALESCE(p.part, '')::text AS part,
       COALESCE(p.state, '')::text AS part_state,
       COALESCE(result_inbox.reviewer, '')::text AS reviewer_id,
       COALESCE(CASE WHEN result_actor.disabled_at IS NOT NULL THEN 'disabled' ELSE result_actor.kind END, '')::text AS reviewer_kind,
       COALESCE(run.holder, '')::text AS holder_id,
       COALESCE(CASE WHEN holder.disabled_at IS NOT NULL THEN 'disabled' ELSE holder.kind END, '')::text AS holder_kind,
       (run.id IS NOT NULL)::boolean AS active_run,
       EXISTS (
    SELECT
    FROM LATERAL (
        SELECT CASE WHEN p.part ~ '^R[1-9][0-9]?$' AND pg_input_is_valid(plan_body.body, 'jsonb')
                    THEN plan_body.body::jsonb -> (substring(p.part, 2)::int - 1) -> 'Depends'
               END AS dependencies
    ) AS plan_part_body
    CROSS JOIN LATERAL jsonb_array_elements_text(
        CASE WHEN jsonb_typeof(plan_part_body.dependencies) = 'array'
             THEN plan_part_body.dependencies ELSE '[]'::jsonb END
    ) AS ref(raw)
    CROSS JOIN LATERAL (
        SELECT upper(btrim(ref.raw)) AS key,
               regexp_match(upper(btrim(ref.raw)), '^[A-Z][A-Z0-9]{1,9}-([1-9][0-9]*)(?::(R[1-9][0-9]?))?$') AS target
    ) AS dep
    LEFT JOIN item dep_item ON dep_item.number = CASE WHEN pg_input_is_valid(dep.target[1], 'integer') THEN dep.target[1]::int END
    WHERE (p.state IN ('missing', 'returned', 'stale', 'resubmit'))
      AND NOT CASE
        WHEN dep.key ~ '^R[1-9][0-9]?$' THEN EXISTS (
            SELECT FROM current_part x
            WHERE x.task_id = p.task_id AND x.plan_rev = p.plan_rev AND x.part = dep.key AND x.state = 'accepted'
        )
        WHEN dep.target[2] IS NOT NULL THEN EXISTS (
            SELECT FROM current_plan cp JOIN current_part x USING (task_id, plan_rev)
            WHERE cp.task_id = dep_item.task_id AND cp.verdict = 'approve'
              AND x.part = dep.target[2] AND x.state = 'accepted'
        )
        WHEN dep.target[1] IS NOT NULL THEN EXISTS (
            SELECT FROM work_progress wp WHERE wp.task_id = dep_item.task_id AND wp.state = 'evidence_complete'
        )
        ELSE false
      END
)::boolean AS dependency_blocked,
       COALESCE(gate.status, '')::text AS critical_status,
       COALESCE(cardinality(p.checks_due) > 0, false)::boolean AS checks_due,
       COALESCE(cardinality(p.repos_due) > 0, false)::boolean AS merge_due,
       COALESCE(p.state = 'accepted' AND p.target_branches <> '{}' AND cardinality(p.repos_due) = 0, false)::boolean AS merge_verified,
       COALESCE(result_origin.origin, '')::text AS decision_origin,
       COALESCE(critical_origin.origin, '')::text AS critical_decision_origin
FROM item i
JOIN task t ON t.id = i.task_id
JOIN work_progress w ON w.task_id = i.task_id
CROSS JOIN viewer
LEFT JOIN current_plan plan ON plan.task_id = i.task_id
LEFT JOIN review_request plan_request ON plan_request.id = plan.request_id
LEFT JOIN inbox plan_inbox ON plan_inbox.id = plan.request_id
LEFT JOIN decision_origin plan_origin ON plan_origin.request_id = plan.request_id
LEFT JOIN submission plan_body ON plan_body.request_id = plan.request_id
LEFT JOIN part_progress p ON (p.task_id, p.plan_rev) = (plan.task_id, plan.plan_rev)
    AND plan.verdict = 'approve'
LEFT JOIN inbox result_inbox ON result_inbox.id = p.request_id AND result_inbox.plan_rev = p.plan_rev
LEFT JOIN decision_origin result_origin ON result_origin.request_id = p.request_id
LEFT JOIN critical_gate gate ON gate.task_id = p.task_id AND gate.part = p.part
LEFT JOIN critical_decision_origin critical_origin ON critical_origin.letter_id = gate.letter_id
    AND gate.plan_rev = p.plan_rev
LEFT JOIN work_run run ON (run.task_id, run.plan_rev, run.part) = (p.task_id, p.plan_rev, p.part)
    AND run.ended_at IS NULL AND run.parent_run_id IS NULL
LEFT JOIN actor owner ON owner.id = t.owner_id
LEFT JOIN actor plan_actor ON plan_actor.id = COALESCE(plan_inbox.reviewer, plan_request.reviewer)
LEFT JOIN actor result_actor ON result_actor.id = result_inbox.reviewer
LEFT JOIN actor holder ON holder.id = run.holder
WHERE (sqlc.arg(repo)::text = '' OR i.repo = sqlc.arg(repo)::text)
ORDER BY i.updated_rev DESC, i.number DESC, p.part;

-- name: ResolveCriticalActionRequest :one
SELECT task_id::text AS task_id, plan_rev, part, page_sha256
FROM critical_request
WHERE letter_id = $1;

-- name: ResolveReviewActionRequest :one
SELECT task_id::text AS task_id, plan_rev, COALESCE(part, '')::text AS part
FROM review_request
WHERE id = $1;

-- name: LockActionReviewer :one
SELECT m.role
FROM project_member m
JOIN actor a ON a.id = m.actor_id
WHERE m.actor_id = sqlc.arg(actor_id)
  AND m.project_id = sqlc.arg(project_id)
  AND a.kind = 'human'
  AND a.disabled_at IS NULL
FOR SHARE OF m, a;

-- name: GetWorkProgressState :one
SELECT state
FROM work_progress
WHERE task_id = sqlc.arg(task_id)::uuid;

-- name: GetPartProgressAndCriticalStatus :one
SELECT p.state,
       COALESCE(g.status, '')::text AS critical_status,
       (CASE
           WHEN COALESCE(p.commits, '{}'::jsonb) <> '{}'::jsonb THEN
               COALESCE((SELECT count(*)::integer FROM unnest(p.checks_due) AS ck WHERE ck <> 'input_versions'), 0)
           ELSE 0
       END)::integer AS blocking_checks_due_count
FROM part_progress p
LEFT JOIN critical_gate g USING (task_id, part)
WHERE p.task_id = sqlc.arg(task_id)::uuid
  AND p.plan_rev = sqlc.arg(plan_rev)
  AND p.part = sqlc.arg(part);

-- name: WorkListChecksDueReturnItems :many
SELECT p.request_id,
       i.repo,
       COALESCE(p.commits ->> i.repo, '')::text AS sha
FROM part_progress p
JOIN item i USING (task_id)
JOIN work_progress w USING (task_id)
JOIN task t ON t.id = p.task_id AND t.closed_status IS NULL
WHERE p.task_id = sqlc.arg(task_id)::uuid
  AND w.state = 'checks_due'
  AND cardinality(p.checks_due) > 0
  AND p.request_id IS NOT NULL;

-- name: LockInboxReview :one
SELECT r.reviewer
FROM review_request r
JOIN inbox i ON i.id = r.id
WHERE r.id = $1
FOR UPDATE OF r;

-- name: LockCriticalReview :one
SELECT r.reviewer,
       (t.owner_id = 'local' OR EXISTS (
           SELECT 1 FROM project_member m JOIN actor a ON a.id = m.actor_id
           WHERE m.actor_id = t.owner_id AND m.project_id = sqlc.arg(project_id) AND a.disabled_at IS NULL
           FOR SHARE OF m, a
       ))::boolean AS owner_allowed
FROM critical_request c
JOIN critical_gate g USING (letter_id, task_id, plan_rev, part, page_sha256)
JOIN current_plan p USING (task_id, plan_rev)
JOIN review_request r ON r.id = p.request_id
JOIN task t ON t.id = c.task_id
WHERE c.letter_id = sqlc.arg(letter_id) AND g.status = 'pending'
FOR UPDATE OF r, c;

-- name: GetCriticalRequestTaskClosedStatus :one
SELECT COALESCE(t.closed_status, '')::text AS closed_status
FROM critical_request c
JOIN task t ON t.id = c.task_id
WHERE c.letter_id = $1;

-- name: IsReviewRequestPlan :one
SELECT (part IS NULL)::boolean AS is_plan
FROM review_request
WHERE id = $1;

-- name: LoadMigrationReservations :many
WITH live_plans AS (
    SELECT task_id, plan_rev FROM current_plan WHERE verdict IS NULL
    UNION ALL
    SELECT task_id, plan_rev FROM approved_plan
)
SELECT t.id::text AS task_id, i.number, s.part, s.paths::jsonb AS paths
FROM item i
JOIN task t ON t.id = i.task_id
JOIN live_plans p ON p.task_id = t.id
JOIN desk_scope s ON (s.task_id, s.plan_rev) = (p.task_id, p.plan_rev)
LEFT JOIN work_progress w ON w.task_id = t.id
WHERE btrim(i.repo) = sqlc.arg(repo)::text
  AND t.id::text <> sqlc.arg(exclude_task_id)::text
  AND t.closed_status IS NULL
  AND COALESCE(w.state, '') NOT IN ('evidence_complete', 'cancelled', 'superseded', 'closed', 'done', 'merged')
  AND jsonb_typeof(s.paths) = 'array';

-- name: GetTaskSupersededBy :one
SELECT COALESCE(superseded_by_task, '')::text AS superseded_by_task
FROM task
WHERE id = sqlc.arg(task_id)::uuid;

-- name: LockTaskSupersedeXact :exec
SELECT pg_advisory_xact_lock(hashtext(current_schema()), hashtext('vernier.task.superseded_by'));

-- name: GetCriticalRequestTaskID :one
SELECT task_id::text AS task_id
FROM critical_request
WHERE letter_id = $1;

-- name: ListInboxTaskIDsByRequestIDs :many
SELECT DISTINCT task_id::text AS task_id
FROM inbox
WHERE id = ANY(sqlc.arg(request_ids)::bigint[])
ORDER BY 1;

-- name: ListOpenQuestionTaskIDsByLetterIDs :many
SELECT DISTINCT mt.task_id::text AS task_id
FROM question q
JOIN letter l ON l.id = q.letter_id
JOIN message m ON m.id = q.letter_id
JOIN message_task mt ON mt.message_id = q.letter_id
JOIN item i ON i.task_id = mt.task_id
LEFT JOIN current_plan cp ON cp.task_id = mt.task_id
WHERE q.letter_id = ANY(sqlc.arg(letter_ids)::bigint[])
  AND COALESCE(q.answer, '')::text = ''
  AND q.plan_rev = COALESCE(cp.plan_rev, 0)::integer
ORDER BY 1;
