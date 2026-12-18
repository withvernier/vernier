CREATE TABLE IF NOT EXISTS pr_deliveries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    repo text NOT NULL CHECK (btrim(repo) <> ''),
    task_key text NOT NULL DEFAULT '',
    source_branch text NOT NULL CHECK (btrim(source_branch) <> ''),
    target_branch text NOT NULL CHECK (btrim(target_branch) <> ''),
    provider text NOT NULL DEFAULT 'unknown' CHECK (provider IN ('gitlab', 'bitbucket', 'github', 'unknown')),
    remote_url text NOT NULL DEFAULT '',
    create_pr_url text NOT NULL DEFAULT '',
    title text NOT NULL DEFAULT '',
    description text NOT NULL DEFAULT '',
    head_sha text NOT NULL DEFAULT '' CHECK (head_sha = '' OR head_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
    status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'merged')),
    published_at timestamptz,
    merged_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (repo, source_branch, target_branch)
);

CREATE INDEX IF NOT EXISTS idx_pr_deliveries_task ON pr_deliveries(task_key, updated_at DESC) WHERE task_key <> '';
CREATE INDEX IF NOT EXISTS idx_pr_deliveries_repo_status ON pr_deliveries(repo, status, updated_at DESC);
