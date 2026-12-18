SELECT EXISTS (
	SELECT 1
	FROM pg_constraint c
	JOIN pg_class t ON t.oid = c.conrelid
	JOIN pg_namespace n ON n.oid = t.relnamespace
	WHERE n.nspname = 'ctx_next'
		AND t.relname = 'coordinator_settings'
		AND c.conname = 'coordinator_settings_wave_budget_check'
		AND pg_get_constraintdef(c.oid) LIKE '%wave_budget >= 0%'
		AND pg_get_constraintdef(c.oid) LIKE '%wave_budget <= 500%'
);
