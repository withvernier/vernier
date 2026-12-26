-- ADR-0062 §2.2 / ADR-0063 §3, §6: Structural Run Lease hold state and checkpointed run_live_snapshot.

ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_active boolean NOT NULL DEFAULT false;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_actor_id text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_reason text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_entered_at timestamptz;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_checkpoint_tree_sha text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_last_released_at timestamptz;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_last_released_by text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_last_released_tree_sha text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_last_changed_files jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_last_origin text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_last_actor_kind text NOT NULL DEFAULT '';
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_last_a0_invalidated boolean NOT NULL DEFAULT false;
ALTER TABLE work_run ADD COLUMN IF NOT EXISTS hold_a0_watermark_id bigint NOT NULL DEFAULT 0;

ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_hold_checkpoint_tree_sha_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_hold_checkpoint_tree_sha_check
	CHECK (hold_checkpoint_tree_sha = '' OR hold_checkpoint_tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$');

ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_hold_last_released_tree_sha_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_hold_last_released_tree_sha_check
	CHECK (hold_last_released_tree_sha = '' OR hold_last_released_tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$');

ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_hold_last_changed_files_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_hold_last_changed_files_check
	CHECK (jsonb_typeof(hold_last_changed_files) = 'array');

ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_hold_last_origin_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_hold_last_origin_check
	CHECK (hold_last_origin IN ('', 'agent_observed', 'human_direct', 'system'));

ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_hold_last_actor_kind_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_hold_last_actor_kind_check
	CHECK (hold_last_actor_kind IN ('', 'agent', 'operator', 'system'));

ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_hold_a0_watermark_id_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_hold_a0_watermark_id_check
	CHECK (hold_a0_watermark_id >= 0);

CREATE INDEX IF NOT EXISTS idx_work_run_active_hold
	ON work_run(id) WHERE ended_at IS NULL AND hold_active;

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
