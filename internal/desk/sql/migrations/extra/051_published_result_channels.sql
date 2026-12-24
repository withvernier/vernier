CREATE TABLE mcp_publication_channel (
    id text PRIMARY KEY DEFAULT replace(gen_random_uuid()::text, '-', '')
        CHECK (id ~ '^[0-9a-f]{32}$'),
    project_id text NOT NULL CHECK (btrim(project_id) <> ''),
    audience_id text NOT NULL CHECK (btrim(audience_id) <> ''),
    connection_id text NOT NULL DEFAULT '',
    UNIQUE (project_id, audience_id, connection_id)
);

CREATE TABLE published_result_revision (
    sequence bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id text NOT NULL REFERENCES mcp_publication_channel (id),
    projection jsonb NOT NULL,
    result_ref text GENERATED ALWAYS AS (projection->>'result_ref') STORED NOT NULL
        CHECK (result_ref <> ''),
    revision bigint GENERATED ALWAYS AS ((projection->>'revision')::bigint) STORED NOT NULL
        CHECK (revision > 0),
    external_key text GENERATED ALWAYS AS (projection->>'external_key') STORED,
    acceptance_origin text GENERATED ALWAYS AS (projection->>'acceptance_origin') STORED NOT NULL
        CHECK (acceptance_origin IN ('human_direct', 'delegated_auto')),
    withdrawn boolean GENERATED ALWAYS AS (projection->>'acceptance' = 'withdrawn') STORED NOT NULL,
    UNIQUE (channel_id, result_ref, revision),
    CHECK (NOT withdrawn OR (
        projection->'summary' IS NOT DISTINCT FROM '""'::jsonb
        AND projection->'basis' IS NOT DISTINCT FROM '[]'::jsonb
    ))
);

CREATE INDEX published_result_channel_sequence_idx
    ON published_result_revision (channel_id, sequence);
CREATE INDEX published_result_external_key_idx
    ON published_result_revision (channel_id, external_key)
    WHERE external_key IS NOT NULL;

CREATE TABLE mcp_consumer_cursor (
    token uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    consumer_id text NOT NULL CHECK (btrim(consumer_id) <> ''),
    permission_fingerprint text NOT NULL,
    sequence bigint NOT NULL CHECK (sequence >= 0),
    snapshot_after text NOT NULL,
    expires_at timestamptz NOT NULL,
    UNIQUE (consumer_id, permission_fingerprint, sequence, snapshot_after)
);

CREATE INDEX mcp_consumer_cursor_expiration_idx
    ON mcp_consumer_cursor (consumer_id, expires_at);
