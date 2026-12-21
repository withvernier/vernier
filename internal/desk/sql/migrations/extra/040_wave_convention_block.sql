ALTER TABLE work_run
	ADD COLUMN IF NOT EXISTS convention_block text NOT NULL DEFAULT '';
