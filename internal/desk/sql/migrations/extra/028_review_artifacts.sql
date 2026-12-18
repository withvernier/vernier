CREATE TABLE IF NOT EXISTS review_artifacts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    request_id bigint REFERENCES review_request(id) ON DELETE CASCADE,
    run_id bigint REFERENCES work_run(id) ON DELETE SET NULL,
    task_key text NOT NULL DEFAULT '',
    part_key text NOT NULL DEFAULT '',
    tree_sha text NOT NULL CHECK (tree_sha ~ '^[0-9a-f]{40}$'),
    kind text NOT NULL CHECK (kind IN ('screenshot', 'command_log', 'http_trace', 'terminal_capture')),
    provenance text NOT NULL CHECK (provenance IN ('harness_captured', 'agent_uploaded')),
    caption text NOT NULL DEFAULT '',
    group_key text NOT NULL DEFAULT '',
    variant text NOT NULL DEFAULT '' CHECK (variant IN ('', 'before', 'after', 'desktop', 'mobile')),
    media_type text NOT NULL CHECK (media_type IN ('image/png', 'image/webp', 'image/jpeg', 'text/plain', 'application/json')),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    blob_sha256 text NOT NULL REFERENCES desk_blobs(sha256),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (request_id IS NOT NULL OR run_id IS NOT NULL OR (btrim(task_key) <> '' AND btrim(part_key) <> ''))
);

CREATE INDEX IF NOT EXISTS idx_review_artifacts_request ON review_artifacts(request_id, id) WHERE request_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_review_artifacts_run ON review_artifacts(run_id, id) WHERE run_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_review_artifacts_task_tree ON review_artifacts(task_key, part_key, tree_sha, id);
