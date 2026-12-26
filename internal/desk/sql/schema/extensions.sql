CREATE TABLE IF NOT EXISTS question (
    letter_id bigint PRIMARY KEY REFERENCES letter,
    plan_rev integer NOT NULL,
    options text[] NOT NULL CHECK (cardinality(options) BETWEEN 2 AND 8),
    answer text CHECK (answer = ANY(options)),
    answered_at timestamptz,
    CHECK ((answer IS NULL) = (answered_at IS NULL))
);
CREATE TABLE IF NOT EXISTS question_impact (
    letter_id bigint NOT NULL REFERENCES question(letter_id),
    task_id uuid NOT NULL REFERENCES task(id),
    option_value text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    PRIMARY KEY (letter_id, task_id, option_value)
);
CREATE INDEX IF NOT EXISTS question_impact_task ON question_impact(task_id, letter_id);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON question_impact
    FOR EACH ROW EXECUTE FUNCTION reject_edit();
CREATE TABLE IF NOT EXISTS jira_comment (
    request_id bigint PRIMARY KEY REFERENCES review_request,
    server text NOT NULL,
    issue text NOT NULL,
    body text NOT NULL,
    status text NOT NULL CHECK(status IN ('draft','unknown','sent')),
    comment_id text
);
CREATE TABLE IF NOT EXISTS desk_spec (
    request_id bigint PRIMARY KEY REFERENCES review_request,
    body text NOT NULL
);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON desk_spec
    FOR EACH ROW EXECUTE FUNCTION reject_edit();
CREATE TABLE IF NOT EXISTS desk_openspec (
    request_id bigint PRIMARY KEY REFERENCES desk_spec,
    bundle jsonb NOT NULL CHECK (jsonb_typeof(bundle) = 'object')
);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON desk_openspec
    FOR EACH ROW EXECUTE FUNCTION reject_edit();
CREATE TABLE IF NOT EXISTS desk_pdf (
    request_id bigint REFERENCES review_request,
    name text NOT NULL,
    digest text NOT NULL,
    content bytea NOT NULL,
    PRIMARY KEY (request_id,name)
);
CREATE TABLE IF NOT EXISTS work_run (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id uuid NOT NULL,
    plan_rev integer NOT NULL,
    part text NOT NULL,
    root text NOT NULL,
    branch text NOT NULL,
    base_sha text NOT NULL,
    holder text NOT NULL DEFAULT 'agent',
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    ended_at timestamptz,
    outcome text CHECK(outcome IN ('stopped','superseded','submitted','handed_off')),
    request_id bigint UNIQUE REFERENCES review_request,
    FOREIGN KEY(task_id,plan_rev,part) REFERENCES plan_part,
    CHECK((outcome IS NULL) = (ended_at IS NULL)),
    CHECK((request_id IS NOT NULL) = (outcome IS NOT DISTINCT FROM 'submitted'))
);
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS holder text NOT NULL DEFAULT 'agent';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS tainted boolean NOT NULL DEFAULT false;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS taint_source text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS tainted_at timestamptz;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS taint_endorsed_at timestamptz;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS taint_endorsed_by text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS session_mode text NOT NULL DEFAULT 'standard';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS wave_id uuid;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS parent_run_id bigint REFERENCES work_run(id);
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS allowed_paths jsonb;
ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_session_mode_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_session_mode_check CHECK(session_mode IN ('standard','pair','wave_worker','quarantine_spoke'));
ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_allowed_paths_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_allowed_paths_check CHECK(allowed_paths IS NULL OR jsonb_typeof(allowed_paths) = 'array');
ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_outcome_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_outcome_check CHECK(outcome IN ('stopped','superseded','submitted','handed_off'));
DROP INDEX IF EXISTS active_part_run;
CREATE UNIQUE INDEX IF NOT EXISTS active_part_run ON work_run(task_id,part) WHERE ended_at IS NULL AND parent_run_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS active_root_run ON work_run(root) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS active_branch_run ON work_run(branch) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_work_run_wave_id ON work_run(wave_id) WHERE wave_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_work_run_parent_run_id ON work_run(parent_run_id) WHERE parent_run_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS run_handoff (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id bigint NOT NULL REFERENCES work_run(id),
    task_id uuid NOT NULL,
    plan_rev integer NOT NULL,
    part text NOT NULL,
    from_holder text NOT NULL,
    to_holder text NOT NULL,
    summary jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(summary) = 'object'),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','accepted','declined','cancelled')),
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    resolved_at timestamptz,
    new_run_id bigint UNIQUE REFERENCES work_run(id),
    FOREIGN KEY(task_id,plan_rev,part) REFERENCES plan_part,
    CHECK (btrim(from_holder) <> '' AND btrim(to_holder) <> ''),
    CHECK ((status = 'pending') = (resolved_at IS NULL)),
    CHECK ((new_run_id IS NOT NULL) = (status = 'accepted'))
);
CREATE UNIQUE INDEX IF NOT EXISTS active_run_handoff ON run_handoff(run_id) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS handoff_by_task ON run_handoff(task_id, id DESC);

CREATE TABLE IF NOT EXISTS critical_request (
    letter_id bigint PRIMARY KEY REFERENCES letter,
    task_id uuid NOT NULL,
    plan_rev integer NOT NULL,
    part text NOT NULL,
    baseline text NOT NULL,
    change_text text NOT NULL,
    page_sha256 text NOT NULL CHECK (page_sha256 ~ '^[0-9a-f]{64}$'),
    FOREIGN KEY(task_id,plan_rev,part) REFERENCES plan_part,
    FOREIGN KEY(letter_id,task_id) REFERENCES message_task
);
CREATE INDEX IF NOT EXISTS critical_by_part ON critical_request(task_id,part,letter_id DESC);
CREATE TABLE IF NOT EXISTS critical_decision (
    letter_id bigint PRIMARY KEY REFERENCES critical_request,
    actor_id text NOT NULL,
    verdict text NOT NULL CHECK(verdict IN ('approve','return')),
    reason text NOT NULL,
    decided_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK(verdict <> 'return' OR btrim(reason) <> '')
);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON critical_request
    FOR EACH ROW EXECUTE FUNCTION reject_edit();
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON critical_decision
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

-- A new plan invalidates the answer without erasing the obligation.
CREATE OR REPLACE VIEW critical_history AS
SELECT x.*, d.actor_id,d.verdict,d.reason,d.decided_at,
       t.owner_id='local' AND r.reviewer='local' AS allowed,
       p.plan_rev<>x.plan_rev OR p.verdict IS DISTINCT FROM 'approve'
           OR EXISTS (SELECT FROM critical_request newer
                WHERE newer.task_id=x.task_id AND newer.part=x.part AND newer.letter_id>x.letter_id) AS obsolete
FROM critical_request x JOIN task t ON t.id=x.task_id
JOIN current_plan p ON p.task_id=x.task_id
JOIN review_request r ON r.id=p.request_id
LEFT JOIN critical_decision d ON d.letter_id=x.letter_id;

CREATE OR REPLACE VIEW critical_gate AS
SELECT DISTINCT ON (task_id,part) task_id,part,letter_id,plan_rev,page_sha256,
       CASE WHEN obsolete THEN 'renew'
            WHEN NOT allowed THEN 'unauthorized'
            WHEN verdict='approve' THEN 'approved'
            WHEN verdict='return' THEN 'returned'
            ELSE 'pending' END AS status
FROM critical_history ORDER BY task_id,part,letter_id DESC;

-- The immutable CP1 submission is the only copy of each part's path list.
CREATE OR REPLACE VIEW desk_scope AS
SELECT p.task_id,p.plan_rev,p.part,
       CASE WHEN r.part IS NULL THEN
         (s.body::jsonb -> (substring(p.part,2)::int-1)) -> 'Paths'
       END AS paths
FROM plan_part p JOIN review_request r USING(task_id,plan_rev)
JOIN submission s ON s.request_id=r.id
WHERE r.part IS NULL;

CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON submission
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

CREATE TABLE IF NOT EXISTS letter_criterion (
    letter_id bigint PRIMARY KEY REFERENCES letter,
    task_id uuid NOT NULL,
    plan_rev integer NOT NULL,
    part text NOT NULL,
    code text NOT NULL,
    criterion_rev integer NOT NULL,
    plan_request_id bigint NOT NULL REFERENCES review_request,
    FOREIGN KEY (letter_id, task_id) REFERENCES message_task,
    FOREIGN KEY (task_id, plan_rev, part, code) REFERENCES part_criterion,
    FOREIGN KEY (task_id, code, criterion_rev) REFERENCES criterion
);
CREATE INDEX IF NOT EXISTS letter_criterion_task ON letter_criterion(task_id, part, letter_id DESC);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON letter_criterion
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

CREATE TABLE IF NOT EXISTS knowledge_reviewed (
    repo text NOT NULL,
    branch text NOT NULL,
    reviewed_commit text NOT NULL,
    change_name text NOT NULL,
    observed_head text NOT NULL,
    letter_id bigint REFERENCES letter,
    PRIMARY KEY (repo, branch, reviewed_commit, change_name)
);

CREATE TABLE IF NOT EXISTS plan_input (
    task_id uuid NOT NULL,
    plan_rev integer NOT NULL,
    part text NOT NULL,
    input_task_id uuid NOT NULL REFERENCES task(id),
    input_part text NOT NULL CHECK (input_part ~ '^R[1-9][0-9]?$'),
    PRIMARY KEY (task_id, plan_rev, part, input_task_id, input_part),
    FOREIGN KEY (task_id, plan_rev, part) REFERENCES plan_part(task_id, plan_rev, part),
    CHECK (NOT (task_id = input_task_id AND part = input_part))
);
CREATE INDEX IF NOT EXISTS plan_input_by_source ON plan_input(input_task_id, input_part);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON plan_input
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

CREATE TABLE IF NOT EXISTS input_check (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id uuid NOT NULL,
    plan_rev integer NOT NULL,
    part text NOT NULL,
    input_set_digest text NOT NULL CHECK (input_set_digest ~ '^[0-9a-f]{64}$'),
    inputs jsonb NOT NULL CHECK (jsonb_typeof(inputs) = 'array' AND jsonb_array_length(inputs) > 0),
    opened_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (task_id, plan_rev, part) REFERENCES plan_part(task_id, plan_rev, part),
    UNIQUE (task_id, plan_rev, part, input_set_digest)
);
CREATE INDEX IF NOT EXISTS input_check_by_part ON input_check(task_id, plan_rev, part, id DESC);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON input_check
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

CREATE TABLE IF NOT EXISTS input_check_outcome (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    check_id bigint NOT NULL REFERENCES input_check(id),
    actor_id text NOT NULL,
    passed boolean NOT NULL,
    evidence_ref text NOT NULL CHECK (btrim(evidence_ref) <> ''),
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS input_check_outcome_by_check ON input_check_outcome(check_id, id DESC);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON input_check_outcome
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

-- Latest accepted (non-stale) submission for each approved task part.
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

CREATE OR REPLACE VIEW input_check_view AS
SELECT ic.id,
       ic.task_id,
       ic.plan_rev,
       ic.part,
       ic.input_set_digest,
       ic.inputs,
       ic.opened_at,
       o.id AS outcome_id,
       o.passed,
       o.evidence_ref,
       o.actor_id,
       o.observed_at,
       NOT EXISTS (
           SELECT FROM input_check newer
           WHERE newer.task_id = ic.task_id
             AND newer.plan_rev = ic.plan_rev
             AND newer.part = ic.part
             AND newer.id > ic.id
       ) AS is_latest,
       CASE
           WHEN EXISTS (
               SELECT FROM input_check newer
               WHERE newer.task_id = ic.task_id
                 AND newer.plan_rev = ic.plan_rev
                 AND newer.part = ic.part
                 AND newer.id > ic.id
           ) THEN
               CASE WHEN o.passed IS TRUE THEN 'superseded_passed'
                    WHEN o.passed IS FALSE THEN 'superseded_failed'
                    ELSE 'superseded' END
           WHEN o.passed IS TRUE THEN 'passed'
           WHEN o.passed IS FALSE THEN 'failed'
           ELSE 'pending'
       END AS status
FROM input_check ic
LEFT JOIN LATERAL (
    SELECT x.*
    FROM input_check_outcome x
    WHERE x.check_id = ic.id
    ORDER BY x.id DESC LIMIT 1
) o ON true;
CREATE TABLE IF NOT EXISTS review_scenario_evidence (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    request_id bigint NOT NULL REFERENCES review_request,
    position integer NOT NULL CHECK (position >= 0),
    capability text NOT NULL DEFAULT '',
    requirement text NOT NULL DEFAULT '',
    scenario text NOT NULL CHECK (btrim(scenario) <> ''),
    required boolean NOT NULL DEFAULT false,
    requirement_version text NOT NULL DEFAULT '',
    c4_test text NOT NULL DEFAULT '',
    executed_test text NOT NULL DEFAULT '',
    status text NOT NULL CHECK (status IN ('passed','failed','skipped','missing')),
    code_sha text NOT NULL DEFAULT '',
    run_report text NOT NULL DEFAULT '',
    UNIQUE (request_id, scenario)
);
CREATE INDEX IF NOT EXISTS review_scenario_evidence_req ON review_scenario_evidence(request_id, position, id);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON review_scenario_evidence
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

CREATE TABLE IF NOT EXISTS test_guard_outcome (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id uuid NOT NULL REFERENCES task(id),
    plan_rev integer NOT NULL,
    part text NOT NULL,
    run_id bigint REFERENCES work_run(id),
    request_id bigint REFERENCES review_request(id),
    code_sha text NOT NULL,
    findings_digest text NOT NULL CHECK (findings_digest ~ '^[0-9a-f]{64}$'),
    passed boolean NOT NULL,
    waived_by_letter bigint REFERENCES critical_request(letter_id),
    findings jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(findings) = 'array'),
    evidence_ref text NOT NULL CHECK (btrim(evidence_ref) <> ''),
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (task_id, plan_rev, part) REFERENCES plan_part(task_id, plan_rev, part)
);
CREATE INDEX IF NOT EXISTS test_guard_outcome_by_part ON test_guard_outcome(task_id, plan_rev, part, id DESC);
CREATE INDEX IF NOT EXISTS test_guard_outcome_by_run ON test_guard_outcome(run_id, id DESC);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON test_guard_outcome
    FOR EACH ROW EXECUTE FUNCTION reject_edit();

CREATE TABLE IF NOT EXISTS run_check_outcome (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id bigint NOT NULL REFERENCES work_run(id),
    task_id uuid NOT NULL REFERENCES task(id),
    plan_rev integer NOT NULL,
    part text NOT NULL,
    check_key text NOT NULL CHECK (btrim(check_key) <> ''),
    source text NOT NULL DEFAULT 'stop_gate' CHECK (btrim(source) <> ''),
    code_sha text NOT NULL CHECK (code_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
    passed boolean NOT NULL,
    exit_code integer NOT NULL DEFAULT 0,
    duration_ms integer NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    evidence_ref text NOT NULL CHECK (btrim(evidence_ref) <> ''),
    output_excerpt text NOT NULL DEFAULT '',
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (task_id, plan_rev, part) REFERENCES plan_part(task_id, plan_rev, part)
);
CREATE INDEX IF NOT EXISTS run_check_outcome_by_run ON run_check_outcome(run_id, check_key, id DESC);
CREATE INDEX IF NOT EXISTS run_check_outcome_by_part ON run_check_outcome(task_id, plan_rev, part, id DESC);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON run_check_outcome
    FOR EACH ROW EXECUTE FUNCTION reject_edit();
