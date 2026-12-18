SELECT (
	(SELECT count(*) = 1
	 FROM information_schema.columns
	 WHERE table_schema = 'ctx_next'
		AND table_name = 'coordinator_dispatch'
		AND column_name = 'resumed_by_dispatch_id')
	AND
	(SELECT count(*) = 1
	 FROM information_schema.columns
	 WHERE table_schema = 'ctx_next'
		AND table_name = 'coordinator_settings'
		AND column_name = 'last_synthesized_intake_id')
);
