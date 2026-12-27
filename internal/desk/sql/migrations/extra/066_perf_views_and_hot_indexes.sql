-- VRN-1315 R1: Eliminate O(N^2) part_basis materialization in current_part,
-- accepted_input_version, and inbox; add hot composite/partial indexes; drop
-- strictly redundant indexes; tune desk_meta fillfactor for HOT updates.

CREATE OR REPLACE VIEW current_part AS
SELECT b.*,r.id AS request_id,r.commits,d.verdict,
    CASE WHEN r.id IS NULL THEN 'missing'
         WHEN r.plan_rev < b.plan_rev AND EXISTS (
            SELECT 1
            FROM review_request q
            JOIN decision dq ON dq.request_id = q.id AND dq.verdict = 'approve'
            LEFT JOIN plan_part prev_pp
              ON prev_pp.task_id = q.task_id AND prev_pp.plan_rev = q.plan_rev AND prev_pp.part = b.part
            WHERE q.task_id = b.task_id AND q.part IS NULL
              AND q.plan_rev >= r.plan_rev AND q.plan_rev < b.plan_rev
              AND (
                  prev_pp.target_branches IS DISTINCT FROM b.target_branches
                  OR (
                      SELECT jsonb_object_agg(pc.code, pc.revision)
                      FROM part_criterion pc
                      WHERE pc.task_id = q.task_id AND pc.plan_rev = q.plan_rev AND pc.part = b.part
                  ) IS DISTINCT FROM b.criteria
              )
         ) THEN 'stale'
         WHEN d.verdict='approve' THEN 'accepted'
         WHEN d.verdict='return' THEN 'returned'
         WHEN r.plan_rev<>b.plan_rev THEN 'resubmit'
         ELSE 'review' END AS state
FROM approved_plan p JOIN part_basis b USING(task_id,plan_rev)
LEFT JOIN LATERAL (
    SELECT * FROM review_request x WHERE x.task_id=b.task_id AND x.part=b.part
    ORDER BY x.id DESC LIMIT 1
) r ON true
LEFT JOIN decision d ON d.request_id=r.id;

CREATE OR REPLACE VIEW inbox AS
SELECT r.id,r.task_id,r.reviewer,r.part,r.plan_rev,r.artifact_ref
FROM review_request r JOIN current_plan p USING(task_id,plan_rev)
WHERE (r.part IS NULL AND p.verdict IS NULL)
   OR (r.part IS NOT NULL AND EXISTS (
       SELECT 1 FROM current_part x
       WHERE x.task_id=r.task_id AND x.plan_rev=r.plan_rev AND x.part=r.part
         AND x.request_id=r.id AND x.state='review'
   ));

CREATE OR REPLACE VIEW accepted_input_version AS
SELECT b.task_id,
       i.number AS task_number,
       t.title AS task_title,
       b.part,
       r.id AS request_id,
       coalesce((b.criteria ->> b.part)::int, 1) AS criterion_rev,
       r.artifact_ref,
       (SELECT count(*)::int
        FROM review_request prev_r
        JOIN decision prev_d ON prev_d.request_id = prev_r.id AND prev_d.verdict = 'approve'
        WHERE prev_r.task_id = b.task_id AND prev_r.part = b.part AND prev_r.id <= r.id) AS version
FROM approved_plan p
JOIN task t ON t.id = p.task_id
JOIN item i ON i.task_id = p.task_id
JOIN part_basis b ON b.task_id = p.task_id AND b.plan_rev = p.plan_rev
JOIN LATERAL (
    SELECT x.*
    FROM review_request x
    JOIN decision d ON d.request_id = x.id AND d.verdict = 'approve'
    WHERE x.task_id = b.task_id AND x.part = b.part
    ORDER BY x.id DESC LIMIT 1
) r ON true
WHERE NOT (r.plan_rev < b.plan_rev AND EXISTS (
    SELECT 1
    FROM review_request q
    JOIN decision dq ON dq.request_id = q.id AND dq.verdict = 'approve'
    LEFT JOIN plan_part prev_pp
        ON prev_pp.task_id = q.task_id AND prev_pp.plan_rev = q.plan_rev AND prev_pp.part = b.part
    WHERE q.task_id = b.task_id AND q.part IS NULL
      AND q.plan_rev >= r.plan_rev AND q.plan_rev < b.plan_rev
      AND (
          prev_pp.target_branches IS DISTINCT FROM b.target_branches
          OR (
              SELECT jsonb_object_agg(pc.code, pc.revision)
              FROM part_criterion pc
              WHERE pc.task_id = q.task_id AND pc.plan_rev = q.plan_rev AND pc.part = b.part
          ) IS DISTINCT FROM b.criteria
      )
));

-- Enable HOT updates on the single-row desk_meta revision counter table.
ALTER TABLE desk_meta SET (fillfactor = 50);

-- Hot composite & partial indexes.
CREATE INDEX IF NOT EXISTS idx_work_run_active_task_id
    ON work_run (task_id, id)
    WHERE ended_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_work_run_task_wave_started_desc
    ON work_run (task_id, started_at DESC, id DESC)
    WHERE wave_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_work_run_started_at_desc
    ON work_run (started_at DESC);

CREATE INDEX IF NOT EXISTS idx_review_request_plan_cover
    ON review_request (task_id, plan_rev DESC)
    INCLUDE (id, reviewer, artifact_ref)
    WHERE part IS NULL;

CREATE INDEX IF NOT EXISTS idx_review_request_part_latest_cover
    ON review_request (task_id, part, id DESC)
    INCLUDE (plan_rev, requested_at)
    WHERE part IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_review_request_part_requested_desc
    ON review_request (requested_at DESC, id DESC)
    WHERE part IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_decision_approved_request
    ON decision (request_id)
    WHERE verdict = 'approve';

CREATE INDEX IF NOT EXISTS idx_decision_decided_at_desc
    ON decision (decided_at DESC, request_id)
    INCLUDE (verdict);

CREATE INDEX IF NOT EXISTS idx_autonomy_audit_log_req_stage
    ON autonomy_audit_log (request_id, stage, updated_at DESC, id DESC)
    WHERE request_id > 0;

CREATE INDEX IF NOT EXISTS idx_coordinator_dispatch_work_run
    ON coordinator_dispatch (work_run_id)
    WHERE work_run_id > 0;

CREATE INDEX IF NOT EXISTS idx_coordinator_dispatch_task_part_plan_ended
    ON coordinator_dispatch (task_id, part_key, plan_version, ended_at);

CREATE INDEX IF NOT EXISTS idx_coordinator_dispatch_resumed_by
    ON coordinator_dispatch (resumed_by_dispatch_id)
    WHERE resumed_by_dispatch_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_coordinator_dispatch_created_status
    ON coordinator_dispatch (created_at DESC, status);

CREATE INDEX IF NOT EXISTS idx_coordinator_dispatch_key_part_plan_status
    ON coordinator_dispatch (task_key, part_key, plan_version, status);

CREATE INDEX IF NOT EXISTS idx_run_check_outcome_observed_run
    ON run_check_outcome (observed_at DESC, run_id);

CREATE INDEX IF NOT EXISTS idx_run_check_outcome_failed_tree
    ON run_check_outcome (run_id, observed_at DESC)
    WHERE NOT passed AND tree_sha <> '';

CREATE INDEX IF NOT EXISTS idx_run_telemetry_run_created_desc
    ON run_telemetry (run_id, created_at DESC)
    WHERE run_id > 0;

CREATE INDEX IF NOT EXISTS idx_letter_pending_id
    ON letter (id)
    WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS idx_letter_private_id
    ON letter (id)
    WHERE private;

CREATE INDEX IF NOT EXISTS idx_letter_linked_user_id
    ON letter (id)
    WHERE status = 'linked' AND NOT private AND sender = 'Вы';

CREATE INDEX IF NOT EXISTS idx_question_unanswered_letter
    ON question (letter_id)
    WHERE answer IS NULL;

CREATE INDEX IF NOT EXISTS idx_context_zones_blob_zone
    ON context_zones (blob_sha256, zone)
    WHERE blob_sha256 IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_git_proof_observed_at_desc
    ON git_proof (observed_at DESC);

CREATE INDEX IF NOT EXISTS idx_git_oob_commit_pending_detected_desc
    ON git_oob_commit (detected_at DESC, id DESC)
    WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS idx_task_attention_created_id
    ON task_attention (created_at DESC, id);

CREATE INDEX IF NOT EXISTS idx_task_attention_open_id
    ON task_attention (id)
    WHERE completed_at IS NULL;

-- Drop strictly redundant duplicate indexes.
DROP INDEX IF EXISTS idx_context_zones_zone;
DROP INDEX IF EXISTS run_check_outcome_by_part;
