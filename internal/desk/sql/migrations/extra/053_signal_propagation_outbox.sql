CREATE TABLE signal_propagation_outbox (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id text NOT NULL,
    connection_id text NOT NULL,
    external_object_id text NOT NULL,
    -- Signal v1 revision tokens are opaque. Use the ledger sequence for ordering.
    revision_num bigint NOT NULL CHECK (revision_num > 0),
    revision text NOT NULL,
    event_kind text NOT NULL CHECK (event_kind IN ('observe', 'withdraw')),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'processed')),
    attempts bigint NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error text,
    created_at timestamptz NOT NULL,
    processed_at timestamptz,
    FOREIGN KEY (project_id, connection_id, external_object_id, revision)
        REFERENCES external_signal_revision,
    UNIQUE (project_id, connection_id, external_object_id, revision_num, event_kind),
    CHECK ((status = 'processed') = (processed_at IS NOT NULL))
);

CREATE INDEX signal_propagation_pending_idx
    ON signal_propagation_outbox (revision_num, id) WHERE status = 'pending';
CREATE INDEX signal_propagation_pending_item_idx
    ON signal_propagation_outbox (project_id, connection_id, external_object_id, revision_num)
    WHERE status = 'pending';

CREATE FUNCTION enqueue_signal_propagation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO signal_propagation_outbox (
        project_id, connection_id, external_object_id, revision_num, revision, event_kind, created_at
    ) VALUES (NEW.project_id, NEW.connection_id, NEW.item, NEW.sequence, NEW.revision, NEW.op, NEW.recorded_at);
    RETURN NEW;
END;
$$;

CREATE TRIGGER enqueue_propagation AFTER INSERT ON external_signal_revision
    FOR EACH ROW EXECUTE FUNCTION enqueue_signal_propagation();

INSERT INTO signal_propagation_outbox (
    project_id, connection_id, external_object_id, revision_num, revision, event_kind, created_at
)
SELECT project_id, connection_id, item, sequence, revision, op, recorded_at
FROM external_signal_revision;
