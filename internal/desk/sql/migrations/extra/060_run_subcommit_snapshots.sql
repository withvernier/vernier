-- ADR-0063 (§3) / ADR-0061 (Phase 2.1): two-tier append-only sub-commit snapshots.
-- Level 1: O(1) per-file write blob snapshots (run_write_blob_snapshot).
-- Level 2: checkpoint worktree tree snapshots (run_live_snapshot).

CREATE TABLE IF NOT EXISTS run_write_blob_snapshot (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	run_id bigint NOT NULL REFERENCES work_run(id),
	task_id uuid NOT NULL REFERENCES task(id),
	part text NOT NULL CHECK (btrim(part) <> ''),
	repo text NOT NULL CHECK (btrim(repo) <> ''),
	seq bigint NOT NULL CHECK (seq > 0),
	tool_call_id text NOT NULL DEFAULT '',
	file_path text NOT NULL CHECK (btrim(file_path) <> ''),
	prev_blob_oid text NOT NULL DEFAULT '' CHECK (prev_blob_oid = '' OR prev_blob_oid ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	new_blob_oid text NOT NULL DEFAULT '' CHECK (new_blob_oid = '' OR new_blob_oid ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	origin_kind text NOT NULL DEFAULT 'agent_observed' CHECK (origin_kind IN ('agent_observed', 'blind_edit', 'human_direct', 'unobserved_diff', 'not_observed')),
	created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
	UNIQUE (run_id, seq),
	CHECK (prev_blob_oid <> '' OR new_blob_oid <> '')
);

CREATE INDEX IF NOT EXISTS idx_run_write_blob_snapshot_run_file_seq
	ON run_write_blob_snapshot(run_id, file_path, seq DESC);

CREATE INDEX IF NOT EXISTS idx_run_write_blob_snapshot_task_part
	ON run_write_blob_snapshot(task_id, part, id DESC);

CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON run_write_blob_snapshot
	FOR EACH ROW EXECUTE FUNCTION reject_edit();

CREATE TABLE IF NOT EXISTS run_live_snapshot (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	run_id bigint NOT NULL REFERENCES work_run(id),
	task_id uuid NOT NULL REFERENCES task(id),
	part text NOT NULL CHECK (btrim(part) <> ''),
	repo text NOT NULL DEFAULT '',
	seq bigint NOT NULL CHECK (seq > 0),
	base_sha text NOT NULL DEFAULT '' CHECK (base_sha = '' OR base_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	parent_tree_sha text NOT NULL DEFAULT '' CHECK (parent_tree_sha = '' OR parent_tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	tree_sha text NOT NULL CHECK (tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	file_blobs jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(file_blobs) = 'object'),
	changed_files jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(changed_files) = 'array'),
	trigger_kind text NOT NULL CHECK (trigger_kind IN ('test_run', 'eval_check', 'hold_enter', 'hold_release', 'operator_request', 'pre_submit')),
	origin_kind text NOT NULL DEFAULT 'agent_observed' CHECK (origin_kind IN ('agent_observed', 'blind_edit', 'human_direct', 'unobserved_diff', 'not_observed', 'system')),
	actor_kind text NOT NULL DEFAULT 'agent' CHECK (actor_kind IN ('agent', 'worker', 'operator', 'system')),
	actor_id text NOT NULL DEFAULT '',
	reason text NOT NULL DEFAULT '',
	a0_invalidated boolean NOT NULL DEFAULT false,
	created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
	UNIQUE (run_id, seq)
);

CREATE INDEX IF NOT EXISTS idx_run_live_snapshot_run_seq
	ON run_live_snapshot(run_id, seq DESC);

CREATE INDEX IF NOT EXISTS idx_run_live_snapshot_task_part
	ON run_live_snapshot(task_id, part, id DESC);

CREATE INDEX IF NOT EXISTS idx_run_live_snapshot_repo_tree
	ON run_live_snapshot(repo, tree_sha);

CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON run_live_snapshot
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
