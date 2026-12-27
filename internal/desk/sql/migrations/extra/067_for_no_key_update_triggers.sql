-- VRN-1325 R1: Switch task row locks in protect_plan, validate_request, and
-- validate_answer triggers from FOR UPDATE to FOR NO KEY UPDATE so concurrent
-- FK inserts referencing task(id) (FOR KEY SHARE) are not blocked while still
-- serializing concurrent trigger mutations on the same task row.

CREATE OR REPLACE FUNCTION protect_plan() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM FROM task WHERE id = NEW.task_id FOR NO KEY UPDATE;
    IF EXISTS (SELECT FROM review_request WHERE task_id=NEW.task_id
               AND plan_rev=NEW.plan_rev AND part IS NULL)
    THEN RAISE EXCEPTION 'plan already presented'; END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION validate_request() RETURNS trigger LANGUAGE plpgsql AS $$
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

CREATE OR REPLACE FUNCTION validate_answer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM FROM task WHERE id = (SELECT task_id FROM review_request WHERE id = NEW.request_id) FOR NO KEY UPDATE;
    IF NOT EXISTS (
        SELECT FROM inbox
        WHERE id = NEW.request_id
            AND (
                reviewer = NEW.actor_id
                OR (reviewer = 'local' AND NEW.actor_id IN ('system:green_autopilot', 'coordinator:chief'))
                OR (
                    reviewer IN ('local', '*')
                    AND EXISTS (
                        SELECT 1
                        FROM project_member pm
                        JOIN actor a ON a.id = pm.actor_id
                        WHERE pm.actor_id = NEW.actor_id
                          AND pm.role IN ('admin', 'maintainer')
                          AND a.disabled_at IS NULL
                    )
                )
            )
    )
    THEN RAISE EXCEPTION 'not current or not assigned'; END IF;
    RETURN NEW;
END $$;
