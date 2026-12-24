ALTER TABLE task_attention ADD UNIQUE (project_id, task_id, id);

CREATE TABLE attention_retry_grant (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    attention_id bigint NOT NULL,
    project_id uuid NOT NULL,
    task_id uuid NOT NULL,
    part_key text NOT NULL CHECK (btrim(part_key) <> ''),
    plan_rev integer NOT NULL CHECK (plan_rev > 0),
    task_rev bigint NOT NULL CHECK (task_rev > 0),
    original_run_id bigint NOT NULL REFERENCES work_run(id),
    action_card_id bigint NOT NULL UNIQUE REFERENCES coordinator_action_card(id),
    attempt_no integer NOT NULL,
    max_attempts integer NOT NULL CHECK (max_attempts > 0),
    next_retry_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    granted_by_actor text NOT NULL CHECK (btrim(granted_by_actor) <> ''),
    reason text NOT NULL CHECK (btrim(reason) <> ''),
    status text NOT NULL DEFAULT 'granted' CHECK (status IN ('granted', 'consumed', 'revoked')),
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    consumed_at timestamptz,
    FOREIGN KEY (project_id, task_id, attention_id) REFERENCES task_attention(project_id, task_id, id),
    FOREIGN KEY (task_id, plan_rev, part_key) REFERENCES plan_part(task_id, plan_rev, part),
    CHECK (attempt_no > max_attempts),
    CHECK (created_at <= next_retry_at AND next_retry_at < expires_at),
    CHECK ((status = 'consumed') = (consumed_at IS NOT NULL)),
    CHECK (consumed_at IS NULL OR (next_retry_at <= consumed_at AND consumed_at < expires_at))
);

CREATE UNIQUE INDEX attention_retry_grant_active_idx
    ON attention_retry_grant (project_id, attention_id) WHERE status = 'granted';

-- Several letters can have been assigned to the same run. Its recovery
-- approval can admit only one additional attempt, regardless of the letter.
CREATE UNIQUE INDEX attention_retry_grant_run_idx
    ON attention_retry_grant (project_id, original_run_id) WHERE status IN ('granted', 'consumed');
