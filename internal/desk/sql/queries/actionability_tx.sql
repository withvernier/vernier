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
),
cp AS MATERIALIZED (
    SELECT task_id, plan_rev, request_id, verdict
    FROM current_plan
),
pp AS MATERIALIZED (
    SELECT task_id, plan_rev, part, target_branches, request_id, state, checks_due, repos_due
    FROM part_progress
),
wp AS MATERIALIZED (
    SELECT t.id AS task_id,
           CASE WHEN p.request_id IS NULL THEN 'needs_plan'
                WHEN p.verdict IS DISTINCT FROM 'approve' THEN 'plan_' || COALESCE(p.verdict, 'review')
                WHEN count(x.part) = 0 OR bool_or(x.state <> 'accepted') THEN 'results_due'
                WHEN bool_or(cardinality(x.checks_due) > 0) THEN 'checks_due'
                WHEN bool_or(cardinality(x.repos_due) > 0) THEN 'merge_due'
                ELSE 'evidence_complete' END::text AS state
    FROM task t
    LEFT JOIN cp p ON p.task_id = t.id
    LEFT JOIN pp x ON x.task_id = t.id
    WHERE t.kind = 'work'
    GROUP BY t.id, p.request_id, p.verdict
),
ib AS MATERIALIZED (
    SELECT r.id, r.reviewer, r.plan_rev
    FROM cp p
    JOIN review_request r ON r.id = p.request_id
    WHERE p.verdict IS NULL
    UNION ALL
    SELECT r.id, r.reviewer, r.plan_rev
    FROM cp p
    JOIN pp x ON x.task_id = p.task_id AND x.plan_rev = p.plan_rev
    JOIN review_request r ON r.id = x.request_id
    WHERE x.state = 'review' AND r.part IS NOT NULL
),
accepted_parts AS MATERIALIZED (
    SELECT p.task_id, p.plan_rev, p.part, COALESCE(c.verdict = 'approve', false) AS on_current_approved
    FROM pp p
    LEFT JOIN cp c ON c.task_id = p.task_id AND c.plan_rev = p.plan_rev
    WHERE p.state = 'accepted'
),
dep_blocked AS MATERIALIZED (
    SELECT DISTINCT p.task_id, p.plan_rev, p.part
    FROM item i
    JOIN cp plan ON plan.task_id = i.task_id AND plan.verdict = 'approve'
    JOIN pp p ON p.task_id = plan.task_id AND p.plan_rev = plan.plan_rev
    JOIN submission plan_body ON plan_body.request_id = plan.request_id
    CROSS JOIN LATERAL (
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
    LEFT JOIN accepted_parts local_dep
        ON dep.key ~ '^R[1-9][0-9]?$'
       AND local_dep.task_id = p.task_id
       AND local_dep.plan_rev = p.plan_rev
       AND local_dep.part = dep.key
    LEFT JOIN accepted_parts ext_part_dep
        ON dep.target[2] IS NOT NULL
       AND ext_part_dep.task_id = dep_item.task_id
       AND ext_part_dep.part = dep.target[2]
       AND ext_part_dep.on_current_approved
    LEFT JOIN wp ext_task_dep
        ON dep.target[1] IS NOT NULL AND dep.target[2] IS NULL
       AND ext_task_dep.task_id = dep_item.task_id
       AND ext_task_dep.state = 'evidence_complete'
    WHERE (sqlc.arg(repo)::text = '' OR i.repo = sqlc.arg(repo)::text)
      AND p.state IN ('missing', 'returned', 'stale', 'resubmit')
      AND NOT CASE
        WHEN dep.key ~ '^R[1-9][0-9]?$' THEN local_dep.task_id IS NOT NULL
        WHEN dep.target[2] IS NOT NULL THEN ext_part_dep.task_id IS NOT NULL
        WHEN dep.target[1] IS NOT NULL THEN ext_task_dep.task_id IS NOT NULL
        ELSE false
      END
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
       (db.task_id IS NOT NULL)::boolean AS dependency_blocked,
       COALESCE(gate.status, '')::text AS critical_status,
       COALESCE(cardinality(p.checks_due) > 0, false)::boolean AS checks_due,
       COALESCE(cardinality(p.repos_due) > 0, false)::boolean AS merge_due,
       COALESCE(p.state = 'accepted' AND p.target_branches <> '{}' AND cardinality(p.repos_due) = 0, false)::boolean AS merge_verified,
       COALESCE(result_origin.origin, '')::text AS decision_origin,
       COALESCE(critical_origin.origin, '')::text AS critical_decision_origin
FROM item i
JOIN task t ON t.id = i.task_id
JOIN wp w ON w.task_id = i.task_id
CROSS JOIN viewer
LEFT JOIN cp plan ON plan.task_id = i.task_id
LEFT JOIN review_request plan_request ON plan_request.id = plan.request_id
LEFT JOIN ib plan_inbox ON plan_inbox.id = plan.request_id
LEFT JOIN decision_origin plan_origin ON plan_origin.request_id = plan.request_id
LEFT JOIN pp p ON (p.task_id, p.plan_rev) = (plan.task_id, plan.plan_rev)
    AND plan.verdict = 'approve'
LEFT JOIN dep_blocked db ON (db.task_id, db.plan_rev, db.part) = (p.task_id, p.plan_rev, p.part)
LEFT JOIN ib result_inbox ON result_inbox.id = p.request_id AND result_inbox.plan_rev = p.plan_rev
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
WITH candidates AS MATERIALIZED (
    SELECT
        t.id AS task_id,
        t.kind,
        i.number,
        h.current_plan_rev,
        h.current_verdict,
        h.approved_plan_rev
    FROM item i
    JOIN task t ON t.id = i.task_id
    JOIN task_plan_head h ON h.task_id = t.id
    WHERE btrim(i.repo) = sqlc.arg(repo)::text
      AND t.id::text <> sqlc.arg(exclude_task_id)::text
      AND t.closed_status IS NULL
      AND (h.current_verdict IS NULL OR h.approved_plan_rev IS NOT NULL)
),
active_tasks AS MATERIALIZED (
    SELECT
        c.task_id,
        c.number,
        c.current_plan_rev,
        c.current_verdict,
        c.approved_plan_rev
    FROM candidates c
    WHERE c.kind <> 'work'
       OR c.current_verdict IS DISTINCT FROM 'approve'
       OR NOT EXISTS (
           SELECT 1
           FROM part_state_projection psp
           WHERE psp.task_id = c.task_id
             AND psp.active
       )
       OR EXISTS (
           SELECT 1
           FROM part_state_projection psp
           WHERE psp.task_id = c.task_id
             AND psp.active
             AND psp.state <> 'accepted'
       )
       OR EXISTS (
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
       )
       OR EXISTS (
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
       )
),
live_plans AS (
    SELECT task_id, number, current_plan_rev AS plan_rev
    FROM active_tasks
    WHERE current_verdict IS NULL
    UNION ALL
    SELECT task_id, number, approved_plan_rev AS plan_rev
    FROM active_tasks
    WHERE approved_plan_rev IS NOT NULL
)
SELECT p.task_id::text AS task_id, p.number, s.part, s.paths::jsonb AS paths
FROM live_plans p
JOIN desk_scope s ON (s.task_id, s.plan_rev) = (p.task_id, p.plan_rev)
WHERE jsonb_typeof(s.paths) = 'array';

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
