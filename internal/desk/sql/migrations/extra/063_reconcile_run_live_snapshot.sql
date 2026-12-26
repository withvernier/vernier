-- ADR-0063 / ADR-0062: reconcile run_live_snapshot schema across 060_run_subcommit_snapshots.sql
-- (VRN-1213) and 062_run_hold.sql (VRN-1223) regardless of which migration ran first.

ALTER TABLE run_live_snapshot
	ADD COLUMN IF NOT EXISTS changed_files jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE run_live_snapshot
	ADD COLUMN IF NOT EXISTS actor_id text NOT NULL DEFAULT '';
ALTER TABLE run_live_snapshot
	ADD COLUMN IF NOT EXISTS reason text NOT NULL DEFAULT '';
ALTER TABLE run_live_snapshot
	ADD COLUMN IF NOT EXISTS a0_invalidated boolean NOT NULL DEFAULT false;

ALTER TABLE run_live_snapshot ALTER COLUMN repo SET DEFAULT '';
ALTER TABLE run_live_snapshot ALTER COLUMN seq TYPE bigint;
ALTER TABLE run_live_snapshot ALTER COLUMN origin_kind SET DEFAULT 'agent_observed';
ALTER TABLE run_live_snapshot ALTER COLUMN actor_kind SET DEFAULT 'agent';

ALTER TABLE run_live_snapshot DROP CONSTRAINT IF EXISTS run_live_snapshot_repo_check;

ALTER TABLE run_live_snapshot DROP CONSTRAINT IF EXISTS run_live_snapshot_changed_files_check;
ALTER TABLE run_live_snapshot ADD CONSTRAINT run_live_snapshot_changed_files_check
	CHECK (jsonb_typeof(changed_files) = 'array');

ALTER TABLE run_live_snapshot DROP CONSTRAINT IF EXISTS run_live_snapshot_origin_kind_check;
ALTER TABLE run_live_snapshot ADD CONSTRAINT run_live_snapshot_origin_kind_check
	CHECK (origin_kind IN ('agent_observed', 'blind_edit', 'human_direct', 'unobserved_diff', 'not_observed', 'system'));

ALTER TABLE run_live_snapshot DROP CONSTRAINT IF EXISTS run_live_snapshot_actor_kind_check;
ALTER TABLE run_live_snapshot ADD CONSTRAINT run_live_snapshot_actor_kind_check
	CHECK (actor_kind IN ('agent', 'worker', 'operator', 'system'));

CREATE INDEX IF NOT EXISTS idx_run_live_snapshot_run_seq
	ON run_live_snapshot(run_id, seq DESC);

CREATE INDEX IF NOT EXISTS idx_run_live_snapshot_task_part
	ON run_live_snapshot(task_id, part, id DESC);

CREATE INDEX IF NOT EXISTS idx_run_live_snapshot_repo_tree
	ON run_live_snapshot(repo, tree_sha);

CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON run_live_snapshot
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
