ALTER TABLE coordinator_journal
	DROP CONSTRAINT coordinator_journal_kind_check,
	ADD CONSTRAINT coordinator_journal_kind_check
		CHECK (kind IN ('note', 'wave_summary', 'daily_digest', 'operator_note', 'chronicle_note', 'external_episode')),
	ADD COLUMN import_project_id uuid,
	ADD COLUMN import_source text,
	ADD COLUMN import_provenance text,
	ADD COLUMN import_observed_at timestamptz,
	ADD COLUMN import_dedup_key text,
	ADD COLUMN import_trace json,
	ADD CONSTRAINT coordinator_journal_external_episode_check CHECK (
		CASE WHEN kind = 'external_episode' THEN
			import_project_id IS NOT NULL
			AND import_source IS NOT NULL
			AND import_source IN ('codex', 'agy', 'claude', 'cursor', 'opencode')
			AND import_provenance IS NOT NULL AND import_provenance = 'untrusted'
			AND import_observed_at IS NOT NULL AND isfinite(import_observed_at)
			AND import_dedup_key IS NOT NULL AND import_dedup_key ~ '^(session|trace):[0-9a-f]{64}$'
			AND import_trace IS NOT NULL AND json_typeof(import_trace) = 'object'
			AND octet_length(convert_to(import_trace::text, 'UTF8')) <= 8192
			AND NOT pinned
		ELSE
			import_project_id IS NULL AND import_source IS NULL AND import_provenance IS NULL
			AND import_observed_at IS NULL AND import_dedup_key IS NULL AND import_trace IS NULL
		END
	);

CREATE UNIQUE INDEX coordinator_journal_external_episode_dedup_idx
	ON coordinator_journal (import_project_id, import_source, import_dedup_key)
	WHERE kind = 'external_episode';
