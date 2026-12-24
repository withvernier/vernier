CREATE TABLE external_connection (
    project_id text NOT NULL CHECK (btrim(project_id) <> ''),
    connection_id text NOT NULL CHECK (btrim(connection_id) <> ''),
    state text NOT NULL CHECK (state IN ('enabled', 'paused', 'revoked')),
    mode text NOT NULL CHECK (mode IN ('snapshot', 'watch')),
    confidentiality text NOT NULL DEFAULT 'private' CHECK (confidentiality IN ('public', 'private')),
    origin_host text NOT NULL DEFAULT '',
    PRIMARY KEY (project_id, connection_id)
);

CREATE TABLE external_signal_revision (
    sequence bigint GENERATED ALWAYS AS IDENTITY,
    project_id text NOT NULL,
    connection_id text NOT NULL,
    item text NOT NULL,
    revision text NOT NULL,
    replaces text,
    op text NOT NULL CHECK (op IN ('observe', 'withdraw')),
    envelope jsonb NOT NULL CHECK (jsonb_typeof(envelope) = 'object'),
    content_sha256 text NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    delivered_by text NOT NULL CHECK (delivered_by IN ('bound_connection', 'assistant_relay')),
    integrity text NOT NULL DEFAULT 'untrusted_external' CHECK (integrity = 'untrusted_external'),
    confidentiality text NOT NULL CHECK (confidentiality IN ('public', 'private')),
    valid_from timestamptz NOT NULL,
    recorded_at timestamptz NOT NULL,
    valid_to timestamptz,
    superseded_at timestamptz,
    invalidated_at timestamptz,
    PRIMARY KEY (project_id, connection_id, item, revision),
    FOREIGN KEY (project_id, connection_id) REFERENCES external_connection,
    FOREIGN KEY (project_id, connection_id, item, replaces) REFERENCES external_signal_revision,
    UNIQUE NULLS NOT DISTINCT (project_id, connection_id, item, replaces),
    CHECK (replaces IS DISTINCT FROM revision),
    CHECK (
        (valid_to IS NULL AND superseded_at IS NULL AND invalidated_at IS NULL)
        OR (valid_to IS NOT NULL AND num_nonnulls(superseded_at, invalidated_at) = 1)
    )
);

CREATE UNIQUE INDEX external_signal_revision_head
    ON external_signal_revision (project_id, connection_id, item) WHERE valid_to IS NULL;

-- Each dependent records its signal anchors, including anchors inherited from its inputs.
CREATE TABLE signal_basis_link (
    project_id text NOT NULL,
    connection_id text NOT NULL,
    item text NOT NULL,
    revision text NOT NULL,
    dependent_kind text NOT NULL CHECK (btrim(dependent_kind) <> ''),
    dependent_id text NOT NULL CHECK (btrim(dependent_id) <> ''),
    status text NOT NULL CHECK (status IN ('active', 'stale_input')),
    stale_at timestamptz,
    PRIMARY KEY (project_id, connection_id, item, revision, dependent_kind, dependent_id),
    FOREIGN KEY (project_id, connection_id, item, revision) REFERENCES external_signal_revision,
    CHECK ((status = 'stale_input') = (stale_at IS NOT NULL))
);

CREATE TABLE decision_origin (
    request_id bigint PRIMARY KEY REFERENCES decision(request_id),
    origin text NOT NULL CHECK (origin IN (
        'machine_verified', 'human_direct', 'human_via_assistant',
        'delegated_auto', 'agent_derived', 'external_ai'
    ))
);

CREATE TRIGGER immutable BEFORE UPDATE OR DELETE ON decision_origin
    FOR EACH ROW EXECUTE FUNCTION reject_edit();
