SELECT (
	to_regclass('ctx_next.agent_friction_report') IS NOT NULL
	AND (
		SELECT count(*) = 19
		FROM information_schema.columns
		WHERE table_schema = 'ctx_next'
			AND table_name = 'agent_friction_report'
			AND column_name IN (
				'id', 'created_at', 'project_key', 'task_key', 'part_key',
				'run_id', 'runner_profile', 'skill_sha', 'category', 'severity',
				'summary', 'suggestion', 'command_hint',
				'corroboration_status', 'corroboration_note', 'corroborating_event_ids',
				'status', 'resolved_card_id', 'updated_at'
			)
	)
	AND EXISTS (
		SELECT 1
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE n.nspname = 'ctx_next'
			AND t.relname = 'coordinator_action_card'
			AND c.conname = 'coordinator_action_card_kind_check'
			AND pg_get_constraintdef(c.oid) LIKE '%harness_improvement%'
	)
);
