SELECT to_regclass('ctx_next.coordinator_journal') IS NOT NULL
	AND (
		SELECT count(*) = 14
		FROM information_schema.columns
		WHERE table_schema = 'ctx_next'
			AND table_name = 'coordinator_journal'
			AND column_name IN (
				'id', 'entry_date', 'kind', 'title', 'body_markdown',
				'facts_json', 'refs_json', 'skill_sha', 'turn_id',
				'confidentiality', 'pinned', 'created_at', 'updated_at', 'search_tsv'
			)
	);
