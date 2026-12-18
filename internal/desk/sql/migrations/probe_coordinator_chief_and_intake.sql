SELECT to_regclass('ctx_next.coordinator_session') IS NOT NULL
	AND to_regclass('ctx_next.coordinator_turn') IS NOT NULL
	AND to_regclass('ctx_next.coordinator_action_card') IS NOT NULL
	AND to_regclass('ctx_next.coordinator_intake_job') IS NOT NULL
	AND (
		SELECT count(*) = 6
		FROM information_schema.columns
		WHERE table_schema = 'ctx_next'
			AND table_name = 'coordinator_settings'
			AND column_name IN (
				'chief_enabled',
				'chief_profile',
				'intake_profile',
				'coalesce_window_ms',
				'max_turns_per_session',
				'intervention_budget_pct'
			)
	);
