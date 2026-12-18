SELECT (
	SELECT count(*) = 2
	FROM information_schema.columns
	WHERE table_schema = 'ctx_next'
		AND table_name = 'coordinator_dispatch'
		AND column_name IN (
			'provider_session_id',
			'interrupted_by_restart'
		)
);
