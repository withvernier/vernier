SELECT (
	EXISTS (
		SELECT 1
		FROM information_schema.columns
		WHERE table_schema = 'ctx_next'
			AND table_name = 'coordinator_dispatch'
			AND column_name = 'skill_sha'
	)
	AND (
		SELECT count(*) = 6
		FROM information_schema.columns
		WHERE table_schema = 'ctx_next'
			AND table_name = 'run_telemetry'
			AND column_name IN (
				'cached_tokens',
				'cache_creation_tokens',
				'dispatch_id',
				'runner_profile',
				'skill_sha',
				'status'
			)
	)
	AND to_regclass('ctx_next.harness_event') IS NOT NULL
	AND to_regclass('ctx_next.agent_telemetry_event') IS NOT NULL
);
