ALTER TABLE coordinator_journal
	ADD COLUMN IF NOT EXISTS task_key TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS part_key TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS run_id BIGINT NOT NULL DEFAULT 0,
	ADD COLUMN IF NOT EXISTS author_role TEXT NOT NULL DEFAULT 'chief'
		CHECK (author_role IN ('chief', 'worker', 'operator')),
	ADD COLUMN IF NOT EXISTS paths_json JSONB NOT NULL DEFAULT '[]'::jsonb
		CHECK (jsonb_typeof(paths_json) = 'array'),
	ADD COLUMN IF NOT EXISTS commit_sha TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS source_inputs_digest TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS blob_sha256 TEXT NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS epistemic_class TEXT NOT NULL DEFAULT 'observed_fact'
		CHECK (epistemic_class IN ('observed_fact', 'agent_hypothesis', 'promoted_norm'));

DO $$
BEGIN
	ALTER TABLE coordinator_journal
		DROP CONSTRAINT IF EXISTS coordinator_journal_kind_check;
	ALTER TABLE coordinator_journal
		ADD CONSTRAINT coordinator_journal_kind_check
			CHECK (kind IN ('note', 'wave_summary', 'daily_digest', 'operator_note', 'chronicle_note'));
END $$;

CREATE INDEX IF NOT EXISTS idx_coordinator_journal_chronicle_lookup
	ON coordinator_journal (task_key, created_at DESC)
	WHERE kind = 'chronicle_note';
