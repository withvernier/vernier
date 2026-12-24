CREATE TABLE shared_context_brief (
    project_id text NOT NULL,
    scope text NOT NULL CHECK (scope IN ('global', 'plan', 'worker', 'chief')),
    revision bigint NOT NULL CHECK (revision > 0),
    body text NOT NULL,
    source_uri text NOT NULL,
    source_revision text NOT NULL,
    content_sha256 text NOT NULL,
    provenance jsonb NOT NULL,
    derived_from jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(derived_from) = 'array'),
    actor_id text NOT NULL,
    run_id bigint NOT NULL,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'stale_input', 'superseded', 'invalidated')),
    valid_from timestamptz NOT NULL,
    valid_to timestamptz,
    recorded_at timestamptz NOT NULL,
    superseded_at timestamptz,
    invalidated_at timestamptz,
    PRIMARY KEY (project_id, scope, revision),
    CHECK (valid_to IS NULL OR valid_to > valid_from)
);

CREATE UNIQUE INDEX shared_context_brief_active_slice_idx
    ON shared_context_brief (project_id, scope) WHERE status = 'active';
CREATE INDEX shared_context_brief_anchor_idx
    ON shared_context_brief (project_id, source_uri, source_revision, content_sha256);
CREATE INDEX shared_context_brief_derived_idx
    ON shared_context_brief USING gin (derived_from jsonb_path_ops) WHERE status = 'active';

CREATE TABLE shared_context_entry (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    project_id text NOT NULL,
    scope text NOT NULL CHECK (scope IN ('global', 'plan', 'worker', 'chief')),
    kind text NOT NULL CHECK (kind IN ('episode', 'observation', 'untrusted_observations')),
    body text NOT NULL,
    source_uri text NOT NULL,
    source_revision text NOT NULL,
    content_sha256 text NOT NULL,
    provenance jsonb NOT NULL,
    derived_from jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(derived_from) = 'array'),
    actor_id text NOT NULL,
    run_id bigint NOT NULL,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'stale_input', 'superseded', 'invalidated')),
    valid_from timestamptz NOT NULL,
    valid_to timestamptz,
    recorded_at timestamptz NOT NULL,
    superseded_at timestamptz,
    invalidated_at timestamptz,
    CHECK (valid_to IS NULL OR valid_to > valid_from)
);

CREATE INDEX shared_context_entry_active_recall_idx
    ON shared_context_entry (project_id, recorded_at DESC, id DESC)
    WHERE status = 'active' AND valid_to IS NULL;
CREATE INDEX shared_context_entry_anchor_idx
    ON shared_context_entry (project_id, source_uri, source_revision, content_sha256);
CREATE INDEX shared_context_entry_derived_idx
    ON shared_context_entry USING gin (derived_from jsonb_path_ops) WHERE status = 'active';

-- Source withdrawals can arrive before a source or any of its dependents is retained.
CREATE TABLE shared_context_invalidation (
    project_id text NOT NULL,
    source_uri text NOT NULL,
    source_revision text NOT NULL,
    reason text NOT NULL,
    actor_id text NOT NULL,
    invalidated_at timestamptz NOT NULL,
    PRIMARY KEY (project_id, source_uri, source_revision)
);
