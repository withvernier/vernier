CREATE TABLE IF NOT EXISTS pr_delivery_tasks (
    delivery_id bigint NOT NULL REFERENCES pr_deliveries(id) ON DELETE CASCADE,
    task_key text NOT NULL CHECK (btrim(task_key) <> ''),
    source_branch text NOT NULL DEFAULT '',
    reviewed_sha text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (delivery_id, task_key)
);

CREATE INDEX IF NOT EXISTS idx_pr_delivery_tasks_task_key ON pr_delivery_tasks(task_key);
