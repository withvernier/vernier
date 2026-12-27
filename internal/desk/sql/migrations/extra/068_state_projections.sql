-- VRN-1328 R1 (Wave C / DB Tier 1): Synchronous trigger-maintained state
-- projections (task_plan_head, part_state_projection) with exact MVCC
-- consistency, O(1) write amplification per mutation, idempotent backfill,
-- and zero-materialization current_plan / approved_plan / current_part views.

CREATE TABLE IF NOT EXISTS task_plan_head (
    task_id             uuid PRIMARY KEY REFERENCES task(id) ON DELETE CASCADE,
    current_plan_rev    integer NOT NULL,
    current_request_id  bigint NOT NULL REFERENCES review_request(id),
    current_verdict     text,
    approved_plan_rev   integer,
    approved_request_id bigint REFERENCES review_request(id),
    updated_at          timestamptz NOT NULL DEFAULT clock_timestamp()
);

ALTER TABLE task_plan_head SET (fillfactor = 80);

CREATE INDEX IF NOT EXISTS idx_task_plan_head_pending
    ON task_plan_head (current_request_id)
    WHERE current_verdict IS NULL;

CREATE INDEX IF NOT EXISTS idx_task_plan_head_approved
    ON task_plan_head (task_id, approved_plan_rev)
    WHERE approved_plan_rev IS NOT NULL;

CREATE TABLE IF NOT EXISTS part_state_projection (
    task_id          uuid NOT NULL REFERENCES task(id) ON DELETE CASCADE,
    plan_rev         integer NOT NULL,
    part             text NOT NULL,
    target_branches  jsonb NOT NULL,
    required_checks  text[] NOT NULL,
    criteria         jsonb NOT NULL,
    request_id       bigint REFERENCES review_request(id),
    request_plan_rev integer,
    commits          jsonb,
    verdict          text,
    state            text NOT NULL,
    active           boolean NOT NULL DEFAULT true,
    stale_locked     boolean NOT NULL DEFAULT false,
    updated_at       timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (task_id, part)
);

ALTER TABLE part_state_projection SET (fillfactor = 80);

CREATE INDEX IF NOT EXISTS idx_part_state_projection_active_plan
    ON part_state_projection (task_id, plan_rev, part)
    WHERE active;

CREATE INDEX IF NOT EXISTS idx_part_state_projection_review
    ON part_state_projection (request_id, task_id, plan_rev, part)
    WHERE active AND state = 'review';

CREATE INDEX IF NOT EXISTS idx_part_state_projection_request_id
    ON part_state_projection (request_id)
    WHERE active AND request_id IS NOT NULL;

CREATE OR REPLACE FUNCTION refresh_task_part_state_projection(p_task_id uuid, p_plan_rev integer)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    -- Parts omitted from p_plan_rev become inactive; any prior submission is
    -- permanently marked stale_locked if the part is later re-introduced.
    UPDATE part_state_projection psp
    SET active       = false,
        stale_locked = psp.stale_locked OR (psp.request_id IS NOT NULL),
        updated_at   = clock_timestamp()
    WHERE psp.task_id = p_task_id
      AND psp.active
      AND NOT EXISTS (
          SELECT 1
          FROM plan_part pp
          WHERE pp.task_id = p_task_id
            AND pp.plan_rev = p_plan_rev
            AND pp.part = psp.part
      );

    -- Upsert all parts of the newly approved plan revision.
    INSERT INTO part_state_projection (
        task_id, plan_rev, part, target_branches, required_checks, criteria,
        request_id, request_plan_rev, commits, verdict, state, active, stale_locked, updated_at
    )
    SELECT pp.task_id,
           pp.plan_rev,
           pp.part,
           pp.target_branches,
           pp.required_checks,
           COALESCE((
               SELECT jsonb_object_agg(pc.code, pc.revision)
               FROM part_criterion pc
               WHERE pc.task_id = pp.task_id
                 AND pc.plan_rev = pp.plan_rev
                 AND pc.part = pp.part
           ), '{}'::jsonb) AS criteria,
           NULL::bigint,
           NULL::integer,
           NULL::jsonb,
           NULL::text,
           'missing'::text,
           true,
           false,
           clock_timestamp()
    FROM plan_part pp
    WHERE pp.task_id = p_task_id
      AND pp.plan_rev = p_plan_rev
    ON CONFLICT (task_id, part) DO UPDATE
    SET plan_rev        = EXCLUDED.plan_rev,
        target_branches = EXCLUDED.target_branches,
        required_checks = EXCLUDED.required_checks,
        criteria        = EXCLUDED.criteria,
        active          = true,
        stale_locked    = CASE
            WHEN part_state_projection.request_id IS NULL THEN false
            WHEN part_state_projection.stale_locked THEN true
            WHEN NOT part_state_projection.active THEN true
            WHEN part_state_projection.target_branches IS DISTINCT FROM EXCLUDED.target_branches
              OR part_state_projection.criteria IS DISTINCT FROM EXCLUDED.criteria THEN true
            ELSE false
        END,
        state           = CASE
            WHEN part_state_projection.request_id IS NULL THEN 'missing'
            WHEN part_state_projection.stale_locked
              OR NOT part_state_projection.active
              OR part_state_projection.target_branches IS DISTINCT FROM EXCLUDED.target_branches
              OR part_state_projection.criteria IS DISTINCT FROM EXCLUDED.criteria THEN 'stale'
            WHEN part_state_projection.verdict = 'approve' THEN 'accepted'
            WHEN part_state_projection.verdict = 'return' THEN 'returned'
            WHEN part_state_projection.request_plan_rev <> EXCLUDED.plan_rev THEN 'resubmit'
            ELSE 'review'
        END,
        updated_at      = clock_timestamp();
END $$;

CREATE OR REPLACE FUNCTION sync_projections_on_review_request() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.part IS NULL THEN
        INSERT INTO task_plan_head (
            task_id, current_plan_rev, current_request_id, current_verdict, updated_at
        )
        VALUES (NEW.task_id, NEW.plan_rev, NEW.id, NULL, clock_timestamp())
        ON CONFLICT (task_id) DO UPDATE
        SET current_plan_rev   = EXCLUDED.current_plan_rev,
            current_request_id = EXCLUDED.current_request_id,
            current_verdict    = NULL,
            updated_at         = clock_timestamp()
        WHERE EXCLUDED.current_plan_rev >= task_plan_head.current_plan_rev;
    ELSE
        UPDATE part_state_projection
        SET request_id       = NEW.id,
            request_plan_rev = NEW.plan_rev,
            commits          = NEW.commits,
            verdict          = NULL,
            stale_locked     = false,
            state            = CASE
                WHEN NEW.plan_rev <> plan_rev THEN 'resubmit'
                ELSE 'review'
            END,
            updated_at       = clock_timestamp()
        WHERE task_id = NEW.task_id
          AND part = NEW.part
          AND (request_id IS NULL OR NEW.id >= request_id);
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION sync_projections_on_decision() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    v_task_id  uuid;
    v_plan_rev integer;
    v_part     text;
BEGIN
    SELECT r.task_id, r.plan_rev, r.part
    INTO v_task_id, v_plan_rev, v_part
    FROM review_request r
    WHERE r.id = NEW.request_id;

    IF NOT FOUND THEN
        RETURN NEW;
    END IF;

    IF v_part IS NULL THEN
        UPDATE task_plan_head
        SET current_verdict     = CASE
                WHEN current_request_id = NEW.request_id THEN NEW.verdict
                ELSE current_verdict
            END,
            approved_plan_rev   = CASE
                WHEN NEW.verdict = 'approve'
                 AND (approved_plan_rev IS NULL OR v_plan_rev >= approved_plan_rev)
                THEN v_plan_rev
                ELSE approved_plan_rev
            END,
            approved_request_id = CASE
                WHEN NEW.verdict = 'approve'
                 AND (approved_plan_rev IS NULL OR v_plan_rev >= approved_plan_rev)
                THEN NEW.request_id
                ELSE approved_request_id
            END,
            updated_at          = clock_timestamp()
        WHERE task_id = v_task_id;

        IF NEW.verdict = 'approve' THEN
            PERFORM refresh_task_part_state_projection(v_task_id, v_plan_rev);
        END IF;
    ELSE
        UPDATE part_state_projection
        SET verdict    = NEW.verdict,
            state      = CASE
                WHEN stale_locked THEN 'stale'
                WHEN NEW.verdict = 'approve' THEN 'accepted'
                WHEN NEW.verdict = 'return' THEN 'returned'
                WHEN request_plan_rev <> plan_rev THEN 'resubmit'
                ELSE 'review'
            END,
            updated_at = clock_timestamp()
        WHERE task_id = v_task_id
          AND part = v_part
          AND request_id = NEW.request_id;
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS trg_sync_projections_on_review_request ON review_request;
CREATE TRIGGER trg_sync_projections_on_review_request
    AFTER INSERT ON review_request
    FOR EACH ROW EXECUTE FUNCTION sync_projections_on_review_request();

DROP TRIGGER IF EXISTS trg_sync_projections_on_decision ON decision;
CREATE TRIGGER trg_sync_projections_on_decision
    AFTER INSERT ON decision
    FOR EACH ROW EXECUTE FUNCTION sync_projections_on_decision();

-- Idempotent backfill directly from append-only base tables so re-applying
-- migration 068 always reconstructs exact projections cleanly.
DELETE FROM part_state_projection;
DELETE FROM task_plan_head;

INSERT INTO task_plan_head (
    task_id, current_plan_rev, current_request_id, current_verdict,
    approved_plan_rev, approved_request_id, updated_at
)
WITH latest_plan AS (
    SELECT DISTINCT ON (r.task_id)
           r.task_id,
           r.plan_rev,
           r.id AS request_id,
           d.verdict
    FROM review_request r
    LEFT JOIN decision d ON d.request_id = r.id
    WHERE r.part IS NULL
    ORDER BY r.task_id, r.plan_rev DESC
),
latest_approved AS (
    SELECT DISTINCT ON (r.task_id)
           r.task_id,
           r.plan_rev,
           r.id AS request_id
    FROM review_request r
    JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
    WHERE r.part IS NULL
    ORDER BY r.task_id, r.plan_rev DESC
)
SELECT lp.task_id,
       lp.plan_rev,
       lp.request_id,
       lp.verdict,
       la.plan_rev,
       la.request_id,
       clock_timestamp()
FROM latest_plan lp
LEFT JOIN latest_approved la ON la.task_id = lp.task_id;

-- Backfill active parts for every task with an approved plan.
INSERT INTO part_state_projection (
    task_id, plan_rev, part, target_branches, required_checks, criteria,
    request_id, request_plan_rev, commits, verdict, state, active, stale_locked, updated_at
)
WITH active_basis AS (
    SELECT h.task_id,
           h.approved_plan_rev AS plan_rev,
           pp.part,
           pp.target_branches,
           pp.required_checks,
           COALESCE((
               SELECT jsonb_object_agg(pc.code, pc.revision)
               FROM part_criterion pc
               WHERE pc.task_id = pp.task_id
                 AND pc.plan_rev = pp.plan_rev
                 AND pc.part = pp.part
           ), '{}'::jsonb) AS criteria
    FROM task_plan_head h
    JOIN plan_part pp
      ON pp.task_id = h.task_id
     AND pp.plan_rev = h.approved_plan_rev
    WHERE h.approved_plan_rev IS NOT NULL
),
scored AS (
    SELECT b.task_id,
           b.plan_rev,
           b.part,
           b.target_branches,
           b.required_checks,
           b.criteria,
           r.id AS request_id,
           r.plan_rev AS request_plan_rev,
           r.commits,
           d.verdict,
           (
               r.id IS NOT NULL
               AND r.plan_rev < b.plan_rev
               AND EXISTS (
                   SELECT 1
                   FROM review_request q
                   JOIN decision dq ON dq.request_id = q.id AND dq.verdict = 'approve'
                   LEFT JOIN plan_part prev_pp
                     ON prev_pp.task_id = q.task_id
                    AND prev_pp.plan_rev = q.plan_rev
                    AND prev_pp.part = b.part
                   WHERE q.task_id = b.task_id
                     AND q.part IS NULL
                     AND q.plan_rev >= r.plan_rev
                     AND q.plan_rev < b.plan_rev
                     AND (
                         prev_pp.target_branches IS DISTINCT FROM b.target_branches
                         OR (
                             SELECT jsonb_object_agg(pc.code, pc.revision)
                             FROM part_criterion pc
                             WHERE pc.task_id = q.task_id
                               AND pc.plan_rev = q.plan_rev
                               AND pc.part = b.part
                         ) IS DISTINCT FROM b.criteria
                     )
               )
           ) AS is_stale
    FROM active_basis b
    LEFT JOIN LATERAL (
        SELECT x.*
        FROM review_request x
        WHERE x.task_id = b.task_id
          AND x.part = b.part
        ORDER BY x.id DESC
        LIMIT 1
    ) r ON true
    LEFT JOIN decision d ON d.request_id = r.id
)
SELECT s.task_id,
       s.plan_rev,
       s.part,
       s.target_branches,
       s.required_checks,
       s.criteria,
       s.request_id,
       s.request_plan_rev,
       s.commits,
       s.verdict,
       CASE
           WHEN s.request_id IS NULL THEN 'missing'
           WHEN s.is_stale THEN 'stale'
           WHEN s.verdict = 'approve' THEN 'accepted'
           WHEN s.verdict = 'return' THEN 'returned'
           WHEN s.request_plan_rev <> s.plan_rev THEN 'resubmit'
           ELSE 'review'
       END AS state,
       true AS active,
       s.is_stale AS stale_locked,
       clock_timestamp()
FROM scored s;

-- Backfill inactive historical parts that had submissions in earlier approved
-- plans but are omitted from the current approved plan so re-adding them in a
-- later plan revision deterministically transitions them to 'stale'.
INSERT INTO part_state_projection (
    task_id, plan_rev, part, target_branches, required_checks, criteria,
    request_id, request_plan_rev, commits, verdict, state, active, stale_locked, updated_at
)
SELECT DISTINCT ON (r.task_id, r.part)
       r.task_id,
       r.plan_rev,
       r.part,
       pp.target_branches,
       pp.required_checks,
       COALESCE((
           SELECT jsonb_object_agg(pc.code, pc.revision)
           FROM part_criterion pc
           WHERE pc.task_id = r.task_id
             AND pc.plan_rev = r.plan_rev
             AND pc.part = r.part
       ), '{}'::jsonb) AS criteria,
       r.id,
       r.plan_rev,
       r.commits,
       d.verdict,
       'stale'::text,
       false,
       true,
       clock_timestamp()
FROM review_request r
JOIN task_plan_head h ON h.task_id = r.task_id AND h.approved_plan_rev IS NOT NULL
JOIN plan_part pp ON pp.task_id = r.task_id AND pp.plan_rev = r.plan_rev AND pp.part = r.part
LEFT JOIN decision d ON d.request_id = r.id
WHERE r.part IS NOT NULL
  AND NOT EXISTS (
      SELECT 1
      FROM part_state_projection psp
      WHERE psp.task_id = r.task_id
        AND psp.part = r.part
  )
ORDER BY r.task_id, r.part, r.id DESC;

-- Switch core state views to O(1) projection lookups.
CREATE OR REPLACE VIEW current_plan AS
SELECT task_id,
       current_plan_rev AS plan_rev,
       current_request_id AS request_id,
       current_verdict AS verdict
FROM task_plan_head;

CREATE OR REPLACE VIEW approved_plan AS
SELECT task_id,
       approved_plan_rev AS plan_rev,
       approved_request_id AS request_id
FROM task_plan_head
WHERE approved_plan_rev IS NOT NULL;

CREATE OR REPLACE VIEW current_part AS
SELECT task_id,
       plan_rev,
       part,
       target_branches,
       required_checks,
       criteria,
       request_id,
       commits,
       verdict,
       state
FROM part_state_projection
WHERE active;
