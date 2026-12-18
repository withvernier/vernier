ALTER TABLE work_run
	ADD COLUMN IF NOT EXISTS session_mode text NOT NULL DEFAULT 'standard',
	ADD COLUMN IF NOT EXISTS wave_id uuid,
	ADD COLUMN IF NOT EXISTS parent_run_id bigint REFERENCES work_run(id),
	ADD COLUMN IF NOT EXISTS allowed_paths jsonb;
ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_session_mode_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_session_mode_check
	CHECK (session_mode IN ('standard','pair','wave_worker','quarantine_spoke'));
ALTER TABLE work_run DROP CONSTRAINT IF EXISTS work_run_allowed_paths_check;
ALTER TABLE work_run ADD CONSTRAINT work_run_allowed_paths_check
	CHECK (allowed_paths IS NULL OR jsonb_typeof(allowed_paths) = 'array');
DROP INDEX IF EXISTS active_part_run;
CREATE UNIQUE INDEX IF NOT EXISTS active_part_run ON work_run(task_id, part) WHERE ended_at IS NULL AND parent_run_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_work_run_wave_id ON work_run(wave_id) WHERE wave_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_work_run_parent_run_id ON work_run(parent_run_id) WHERE parent_run_id IS NOT NULL;
