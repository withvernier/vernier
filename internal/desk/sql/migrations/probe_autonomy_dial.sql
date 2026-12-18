SELECT EXISTS (
	SELECT 1
	FROM information_schema.columns
	WHERE table_schema = 'ctx_next'
		AND table_name = 'coordinator_settings'
		AND column_name = 'autonomy_mode'
) AND EXISTS (
	SELECT 1
	FROM information_schema.columns
	WHERE table_schema = 'ctx_next'
		AND table_name = 'coordinator_settings'
		AND column_name = 'audit_sample_pct'
) AND EXISTS (
	SELECT 1
	FROM information_schema.columns
	WHERE table_schema = 'ctx_next'
		AND table_name = 'coordinator_settings'
		AND column_name = 'merge_veto_seconds'
) AND to_regclass('ctx_next.autonomy_audit_log') IS NOT NULL
  AND EXISTS (
	SELECT 1
	FROM pg_proc p
	JOIN pg_namespace n ON n.oid = p.pronamespace
	WHERE n.nspname = 'ctx_next'
		AND p.proname = 'validate_answer'
		AND pg_get_functiondef(p.oid) LIKE '%system:green_autopilot%'
);
