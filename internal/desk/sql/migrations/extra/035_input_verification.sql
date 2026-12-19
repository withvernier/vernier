-- An upstream plan can invalidate an accepted version without creating a new
-- input_check. Keep the old outcome in history, including on existing desks.
CREATE OR REPLACE VIEW input_check_view AS
WITH checks AS (
    SELECT ic.*,
           NOT EXISTS (
               SELECT FROM input_check newer
               WHERE (newer.task_id, newer.plan_rev, newer.part) = (ic.task_id, ic.plan_rev, ic.part)
                 AND newer.id > ic.id
               UNION ALL
               SELECT FROM plan_input pi
               LEFT JOIN accepted_input_version av
                 ON av.task_id = pi.input_task_id AND av.part = pi.input_part
               WHERE (pi.task_id, pi.plan_rev, pi.part) = (ic.task_id, ic.plan_rev, ic.part)
                 AND (av.request_id IS NULL OR NOT ic.inputs @> jsonb_build_array(jsonb_build_object(
                     'task_id', pi.input_task_id, 'part', pi.input_part,
                     'request_id', av.request_id, 'criterion_rev', av.criterion_rev,
                     'artifact_ref', av.artifact_ref)))
           ) AS is_latest
    FROM input_check ic
)
SELECT ic.id, ic.task_id, ic.plan_rev, ic.part, ic.input_set_digest, ic.inputs, ic.opened_at,
       o.id AS outcome_id, o.passed, o.evidence_ref, o.actor_id, o.observed_at, ic.is_latest,
       CASE
           WHEN NOT ic.is_latest THEN
               CASE WHEN o.passed IS TRUE THEN 'superseded_passed'
                    WHEN o.passed IS FALSE THEN 'superseded_failed'
                    ELSE 'superseded' END
           WHEN o.passed IS TRUE THEN 'passed'
           WHEN o.passed IS FALSE THEN 'failed'
           ELSE 'pending'
       END AS status
FROM checks ic
LEFT JOIN LATERAL (
    SELECT x.*
    FROM input_check_outcome x
    WHERE x.check_id = ic.id
    ORDER BY x.id DESC LIMIT 1
) o ON true;

-- For parts with inputs, only a versioned verification can satisfy this key.
-- Ordinary checks (including a namesake on a part without inputs) keep their
-- existing latest-attempt semantics.
CREATE OR REPLACE VIEW part_progress AS
SELECT p.*,
    ARRAY(SELECT k FROM unnest(p.required_checks) k WHERE CASE
        WHEN k = 'input_versions' AND EXISTS (
            SELECT FROM plan_input pi
            WHERE (pi.task_id, pi.plan_rev, pi.part) = (p.task_id, p.plan_rev, p.part)
        ) THEN NOT EXISTS (
            SELECT FROM input_check_view ic
            WHERE (ic.task_id, ic.plan_rev, ic.part) = (p.task_id, p.plan_rev, p.part)
              AND ic.is_latest AND ic.passed
        )
        ELSE NOT COALESCE((
            SELECT o.passed FROM check_attempt a LEFT JOIN check_outcome o ON o.attempt_id=a.id
            WHERE a.request_id=p.request_id AND a.check_key=k ORDER BY a.id DESC LIMIT 1
        ),false)
    END) AS checks_due,
    ARRAY(SELECT t.key FROM jsonb_each_text(p.target_branches) t WHERE NOT EXISTS (
        SELECT FROM git_proof g WHERE g.request_id=p.request_id AND g.repo=t.key
        AND g.branch=t.value AND g.reviewed_commit=p.commits->>t.key
    ) ORDER BY t.key) AS repos_due
FROM current_part p;
