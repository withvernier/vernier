ALTER TABLE message_provenance
    ADD COLUMN authorship text NOT NULL DEFAULT 'legacy_unknown'
    CHECK (authorship IN ('human_direct', 'delegated_auto', 'agent', 'system', 'external', 'legacy_unknown'));

CREATE TABLE task_attention (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id uuid NOT NULL,
    task_id uuid NOT NULL,
    source_letter_id bigint NOT NULL REFERENCES message_provenance(message_id),
    source_actor_id text NOT NULL CHECK (btrim(source_actor_id) <> ''),
    source_authorship text NOT NULL CHECK (source_authorship = 'human_direct'),
    source_role text NOT NULL CHECK (source_role IN ('admin', 'maintainer', 'member')),
    source_credential_ref text,
    plan_rev integer,
    part_key text,
    criterion_rev integer,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN (
        'pending', 'claimed', 'routing', 'waiting_worker', 'waiting_approval', 'deferred',
        'replied', 'completed', 'escalated', 'superseded'
    )),
    available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    attempt_count integer NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    claim_token uuid,
    claim_until timestamptz,
    assigned_run_id bigint REFERENCES work_run(id),
    chief_turn_id bigint REFERENCES coordinator_turn(id),
    action_card_id bigint REFERENCES coordinator_action_card(id),
    outcome_kind text,
    outcome_ref text,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    completed_at timestamptz,
    UNIQUE (project_id, task_id, source_letter_id),
    FOREIGN KEY (source_letter_id, task_id) REFERENCES message_task (message_id, task_id),
    CHECK (
        (status IN ('claimed', 'routing') AND claim_token IS NOT NULL AND claim_until IS NOT NULL)
        OR
        (status NOT IN ('claimed', 'routing') AND claim_token IS NULL AND claim_until IS NULL)
    ),
    CHECK ((status IN ('replied', 'completed', 'escalated', 'superseded')) = (completed_at IS NOT NULL)),
    CHECK (completed_at IS NULL OR (
        outcome_kind IS NOT NULL AND btrim(outcome_kind) <> ''
        AND outcome_ref IS NOT NULL AND btrim(outcome_ref) <> ''
    ))
);

CREATE INDEX task_attention_ready_idx ON task_attention (project_id, available_at, id)
    WHERE status IN ('pending', 'deferred');
CREATE INDEX task_attention_expired_idx ON task_attention (project_id, claim_until, id)
    WHERE status IN ('claimed', 'routing');
