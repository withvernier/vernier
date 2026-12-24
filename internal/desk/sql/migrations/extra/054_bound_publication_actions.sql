CREATE TABLE mcp_bound_publication_approval (
    payload_digest text PRIMARY KEY CHECK (payload_digest ~ '^[0-9a-f]{64}$'),
    origin text NOT NULL CHECK (origin = 'human_direct'),
    approved_by text NOT NULL CHECK (btrim(approved_by) <> ''),
    approved_at timestamptz NOT NULL,
    target_system text NOT NULL CHECK (btrim(target_system) <> ''),
    recipient_ref text NOT NULL CHECK (btrim(recipient_ref) <> ''),
    text_sha256 text NOT NULL CHECK (text_sha256 ~ '^[0-9a-f]{64}$'),
    result_ref text NOT NULL CHECK (btrim(result_ref) <> ''),
    result_revision bigint NOT NULL CHECK (result_revision > 0),
    permission_digest text NOT NULL CHECK (btrim(permission_digest) <> ''),
    tool_schema_sha256 text NOT NULL CHECK (tool_schema_sha256 ~ '^[0-9a-f]{64}$'),
    revoked_at timestamptz
);

CREATE TABLE mcp_outbound_action (
    payload_digest text PRIMARY KEY REFERENCES mcp_bound_publication_approval (payload_digest),
    status text NOT NULL CHECK (status IN ('unknown', 'delivered', 'failed')),
    attempts integer NOT NULL CHECK (attempts > 0),
    external_message_id text,
    updated_at timestamptz NOT NULL,
    CHECK ((status = 'delivered') = (external_message_id IS NOT NULL)),
    CHECK (external_message_id IS NULL OR btrim(external_message_id) <> '')
);

CREATE INDEX mcp_bound_publication_echo_idx
    ON mcp_bound_publication_approval (target_system, recipient_ref, text_sha256);
