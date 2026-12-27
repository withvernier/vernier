-- PostgreSQL 17. Apply in a transaction for SET LOCAL.
CREATE SCHEMA ctx_next;
SET LOCAL search_path = ctx_next, pg_catalog;

CREATE TABLE task (
    id uuid PRIMARY KEY,
    parent_id uuid REFERENCES task,
    kind text NOT NULL CHECK (kind IN ('work','group')),
    title text NOT NULL CHECK (btrim(title) <> ''),
    owner_id text NOT NULL,
    proposal_id text UNIQUE,
    CHECK (parent_id IS DISTINCT FROM id)
);
CREATE INDEX task_parent ON task(parent_id);

CREATE FUNCTION validate_parent() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.parent_id IS NOT NULL AND NOT EXISTS (
        SELECT FROM task WHERE id = NEW.parent_id AND kind = 'group'
    ) THEN RAISE EXCEPTION 'expected existing group parent'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER validate_parent BEFORE INSERT ON task
    FOR EACH ROW EXECUTE FUNCTION validate_parent();

-- An address includes the source. Equal content hashes do not confer access.
CREATE TABLE source_version (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_id text NOT NULL,
    object_key text NOT NULL,
    revision text NOT NULL,
    digest text NOT NULL,
    UNIQUE (source_id, object_key, revision)
);
CREATE TABLE architecture_link (
    source_version_id bigint NOT NULL REFERENCES source_version,
    from_node text NOT NULL, relation text NOT NULL, to_node text NOT NULL,
    evidence text NOT NULL CHECK (evidence IN ('declaration','allowed_import','symbol','wiring')),
    locator text NOT NULL,
    PRIMARY KEY (source_version_id, from_node, relation, to_node, evidence, locator)
);
CREATE INDEX architecture_reverse ON architecture_link(to_node, source_version_id);

CREATE TABLE criterion (
    task_id uuid NOT NULL REFERENCES task,
    code text NOT NULL, revision integer NOT NULL CHECK (revision > 0),
    meaning text NOT NULL CHECK (btrim(meaning) <> ''),
    source_version_id bigint REFERENCES source_version,
    locator text,
    PRIMARY KEY (task_id, code, revision)
);
CREATE TABLE plan (
    task_id uuid NOT NULL REFERENCES task,
    rev integer NOT NULL CHECK (rev > 0),
    body_ref text NOT NULL,
    PRIMARY KEY (task_id, rev)
);
CREATE TABLE plan_part (
    task_id uuid NOT NULL, plan_rev integer NOT NULL, part text NOT NULL CHECK (btrim(part) <> ''),
    target_branches jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(target_branches)='object'),
    required_checks text[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (task_id, plan_rev, part),
    FOREIGN KEY (task_id, plan_rev) REFERENCES plan
);
CREATE TABLE part_criterion (
    task_id uuid NOT NULL, plan_rev integer NOT NULL, part text NOT NULL,
    code text NOT NULL, revision integer NOT NULL,
    PRIMARY KEY (task_id, plan_rev, part, code),
    FOREIGN KEY (task_id, plan_rev, part) REFERENCES plan_part,
    FOREIGN KEY (task_id, code, revision) REFERENCES criterion
);

-- A plan or a concrete submission is presented once per request.
CREATE TABLE review_request (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id uuid NOT NULL, plan_rev integer NOT NULL,
    part text,
    reviewer text NOT NULL, requested_by text NOT NULL,
    artifact_ref text NOT NULL CHECK (btrim(artifact_ref) <> ''),
    commits jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(commits)='object'),
    requested_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (task_id, plan_rev) REFERENCES plan,
    FOREIGN KEY (task_id, plan_rev, part) REFERENCES plan_part,
    CHECK (part IS NOT NULL OR commits = '{}')
);
CREATE UNIQUE INDEX one_plan_request ON review_request(task_id,plan_rev) WHERE part IS NULL;
CREATE INDEX latest_submission ON review_request(task_id,part,id DESC);
CREATE TABLE decision (
    request_id bigint PRIMARY KEY REFERENCES review_request,
    actor_id text NOT NULL, verdict text NOT NULL CHECK (verdict IN ('approve','return')),
    reason text, decided_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE FUNCTION protect_plan() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM FROM task WHERE id = NEW.task_id FOR NO KEY UPDATE;
    IF EXISTS (SELECT FROM review_request WHERE task_id=NEW.task_id
               AND plan_rev=NEW.plan_rev AND part IS NULL)
    THEN RAISE EXCEPTION 'plan already presented'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER protect_parts BEFORE INSERT ON plan_part
    FOR EACH ROW EXECUTE FUNCTION protect_plan();
CREATE TRIGGER protect_criteria BEFORE INSERT ON part_criterion
    FOR EACH ROW EXECUTE FUNCTION protect_plan();

CREATE VIEW current_plan AS
SELECT DISTINCT ON (r.task_id) r.task_id,r.plan_rev,r.id AS request_id,d.verdict
FROM review_request r LEFT JOIN decision d ON d.request_id=r.id
WHERE r.part IS NULL ORDER BY r.task_id,r.plan_rev DESC;

-- The last authorized baseline remains readable during reconsideration.
CREATE VIEW approved_plan AS
SELECT DISTINCT ON (r.task_id) r.task_id,r.plan_rev,r.id AS request_id
FROM review_request r JOIN decision d ON d.request_id=r.id
WHERE r.part IS NULL AND d.verdict='approve'
ORDER BY r.task_id,r.plan_rev DESC;

CREATE FUNCTION validate_request() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE targets jsonb;
BEGIN
    PERFORM FROM task WHERE id=NEW.task_id AND kind='work' FOR NO KEY UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'expected work task'; END IF;
    IF NEW.part IS NULL THEN
        IF EXISTS (SELECT FROM current_plan WHERE task_id=NEW.task_id AND plan_rev>=NEW.plan_rev)
        THEN RAISE EXCEPTION 'superseded plan'; END IF;
        IF NOT EXISTS (SELECT FROM plan WHERE task_id=NEW.task_id AND rev=NEW.plan_rev
                       AND body_ref=NEW.artifact_ref)
        THEN RAISE EXCEPTION 'wrong plan reference'; END IF;
        IF NOT EXISTS (SELECT FROM plan_part WHERE task_id=NEW.task_id AND plan_rev=NEW.plan_rev)
           OR EXISTS (SELECT FROM plan_part p WHERE p.task_id=NEW.task_id AND p.plan_rev=NEW.plan_rev
                   AND NOT EXISTS (SELECT FROM part_criterion c
                        WHERE (c.task_id,c.plan_rev,c.part)=(p.task_id,p.plan_rev,p.part)))
        THEN RAISE EXCEPTION 'empty plan or part'; END IF;
        IF EXISTS (SELECT FROM part_criterion WHERE task_id=NEW.task_id AND plan_rev=NEW.plan_rev
                   GROUP BY code HAVING min(revision)<>max(revision))
        THEN RAISE EXCEPTION 'mixed revisions'; END IF;
    ELSE
        IF NOT EXISTS (SELECT FROM current_plan WHERE task_id=NEW.task_id
                       AND plan_rev=NEW.plan_rev AND verdict='approve')
        THEN RAISE EXCEPTION 'plan not approved'; END IF;
        SELECT target_branches INTO targets FROM plan_part
        WHERE task_id=NEW.task_id AND plan_rev=NEW.plan_rev AND part=NEW.part;
        IF targets IS NULL OR NOT (targets ?& ARRAY(SELECT jsonb_object_keys(NEW.commits)))
           OR NOT (NEW.commits ?& ARRAY(SELECT jsonb_object_keys(targets)))
           OR EXISTS (SELECT FROM jsonb_each(NEW.commits) e WHERE jsonb_typeof(e.value)<>'string'
              OR btrim(NEW.commits->>e.key)='' OR jsonb_typeof(targets->e.key)<>'string'
              OR btrim(targets->>e.key)='')
        THEN RAISE EXCEPTION 'repository set mismatch'; END IF;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER validate_request BEFORE INSERT ON review_request
    FOR EACH ROW EXECUTE FUNCTION validate_request();

-- Compare only the obligations of this part, across all intervening presented plans.
CREATE VIEW part_basis AS
SELECT p.task_id,p.plan_rev,p.part,p.target_branches,p.required_checks,
       jsonb_object_agg(c.code,c.revision) AS criteria
FROM plan_part p JOIN part_criterion c USING(task_id,plan_rev,part)
GROUP BY p.task_id,p.plan_rev,p.part;

CREATE VIEW current_part AS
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

CREATE VIEW inbox AS
SELECT r.id,r.task_id,r.reviewer,r.part,r.plan_rev,r.artifact_ref
FROM review_request r JOIN current_plan p USING(task_id,plan_rev)
WHERE (r.part IS NULL AND p.verdict IS NULL)
   OR (r.part IS NOT NULL AND EXISTS (
       SELECT 1 FROM current_part x
       WHERE x.task_id=r.task_id AND x.plan_rev=r.plan_rev AND x.part=r.part
         AND x.request_id=r.id AND x.state='review'
   ));

CREATE FUNCTION validate_answer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM FROM task WHERE id=(SELECT task_id FROM review_request WHERE id=NEW.request_id) FOR NO KEY UPDATE;
    IF NOT EXISTS (SELECT FROM inbox WHERE id=NEW.request_id AND reviewer=NEW.actor_id)
    THEN RAISE EXCEPTION 'not current or not assigned'; END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER validate_answer BEFORE INSERT ON decision
    FOR EACH ROW EXECUTE FUNCTION validate_answer();

CREATE TABLE check_attempt (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    request_id bigint NOT NULL REFERENCES review_request,
    check_key text NOT NULL,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX check_order ON check_attempt(request_id,check_key,id DESC);
CREATE TABLE check_outcome (
    attempt_id bigint PRIMARY KEY REFERENCES check_attempt,
    passed boolean NOT NULL, evidence_ref text NOT NULL,
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE git_proof (
    request_id bigint NOT NULL REFERENCES review_request, repo text NOT NULL,
    branch text NOT NULL, reviewed_commit text NOT NULL, observed_head text NOT NULL,
    evidence_ref text NOT NULL, observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(request_id,repo,branch,reviewed_commit,observed_head)
);
CREATE VIEW part_progress AS
SELECT p.*,
    ARRAY(SELECT k FROM unnest(p.required_checks) k WHERE NOT COALESCE((
        SELECT o.passed FROM check_attempt a LEFT JOIN check_outcome o ON o.attempt_id=a.id
        WHERE a.request_id=p.request_id AND a.check_key=k ORDER BY a.id DESC LIMIT 1
    ),false)) AS checks_due,
    ARRAY(SELECT t.key FROM jsonb_each_text(p.target_branches) t WHERE NOT EXISTS (
        SELECT FROM git_proof g WHERE g.request_id=p.request_id AND g.repo=t.key
        AND g.branch=t.value AND g.reviewed_commit=p.commits->>t.key
    ) ORDER BY t.key) AS repos_due
FROM current_part p;

CREATE VIEW work_progress AS
SELECT t.id AS task_id,
    CASE WHEN p.request_id IS NULL THEN 'needs_plan'
         WHEN p.verdict IS DISTINCT FROM 'approve' THEN 'plan_'||coalesce(p.verdict,'review')
         WHEN count(x.part)=0 OR bool_or(x.state<>'accepted') THEN 'results_due'
         WHEN bool_or(cardinality(x.checks_due)>0) THEN 'checks_due'
         WHEN bool_or(cardinality(x.repos_due)>0) THEN 'merge_due'
         ELSE 'evidence_complete' END AS state
FROM task t LEFT JOIN current_plan p ON p.task_id=t.id
LEFT JOIN part_progress x ON x.task_id=t.id
WHERE t.kind='work' GROUP BY t.id,p.request_id,p.verdict;

-- Private links have their own read boundary. The owner of these tables is trusted.
CREATE TABLE message (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account text NOT NULL, thread_key text NOT NULL, external_id text NOT NULL,
    UNIQUE(account,external_id)
);
CREATE TABLE message_task (
    message_id bigint REFERENCES message, task_id uuid REFERENCES task,
    PRIMARY KEY (message_id,task_id)
);
CREATE TABLE message_reader (
    message_id bigint REFERENCES message, reader name NOT NULL,
    PRIMARY KEY (message_id,reader)
);
CREATE TABLE task_reader (
    task_id uuid REFERENCES task, reader name NOT NULL,
    PRIMARY KEY (task_id,reader)
);
CREATE VIEW visible_links WITH (security_barrier=true) AS
SELECT m.id,m.thread_key,l.task_id
FROM message m JOIN message_task l ON m.id=l.message_id
JOIN message_reader mr ON mr.message_id=m.id AND mr.reader=current_user
JOIN task_reader tr ON tr.task_id=l.task_id AND tr.reader=current_user;

CREATE FUNCTION reject_edit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'append only';
END $$;
DO $$
DECLARE tab text;
BEGIN
    FOREACH tab IN ARRAY ARRAY['task','plan','plan_part','criterion','part_criterion',
        'source_version','architecture_link','review_request','decision','check_attempt',
        'check_outcome','git_proof','message']
    LOOP
        EXECUTE format('CREATE TRIGGER immutable BEFORE UPDATE OR DELETE ON %I
                        FOR EACH ROW EXECUTE FUNCTION reject_edit()',tab);
    END LOOP;
END $$;
