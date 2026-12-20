CREATE TABLE IF NOT EXISTS agent_friction_report (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	created_at timestamptz NOT NULL DEFAULT now(),
	project_key text NOT NULL DEFAULT '',
	task_key text NOT NULL DEFAULT '',
	part_key text NOT NULL DEFAULT '',
	run_id bigint NOT NULL DEFAULT 0 CHECK (run_id >= 0),
	runner_profile text NOT NULL DEFAULT '',
	skill_sha text NOT NULL DEFAULT '',
	category text NOT NULL CHECK (category IN (
		'skill_unclear',
		'cli_ergonomics',
		'hook_false_positive',
		'path_conflict',
		'missing_context',
		'slow_tests',
		'env_tooling',
		'spec_ambiguity',
		'none'
	)),
	severity text NOT NULL DEFAULT 'low' CHECK (severity IN ('low', 'med', 'high')),
	summary text NOT NULL CHECK (btrim(summary) <> ''),
	suggestion text NOT NULL DEFAULT '',
	command_hint text NOT NULL DEFAULT '',
	corroboration_status text NOT NULL DEFAULT 'uncorroborated' CHECK (corroboration_status IN (
		'corroborated', 'uncorroborated', 'contradicted'
	)),
	corroboration_note text NOT NULL DEFAULT '',
	corroborating_event_ids jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(corroborating_event_ids) = 'array'),
	status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'triaged', 'resolved', 'wontfix')),
	resolved_card_id bigint CHECK (resolved_card_id IS NULL OR resolved_card_id > 0),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_agent_friction_report_status_created
	ON agent_friction_report(status, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_agent_friction_report_cat_skill
	ON agent_friction_report(category, skill_sha, status);

CREATE INDEX IF NOT EXISTS idx_agent_friction_report_task_part
	ON agent_friction_report(task_key, part_key, created_at DESC);

ALTER TABLE coordinator_action_card
	DROP CONSTRAINT IF EXISTS coordinator_action_card_kind_check;

ALTER TABLE coordinator_action_card
	ADD CONSTRAINT coordinator_action_card_kind_check
	CHECK (kind IN (
		'dispatch_batch', 'plan_proposal', 'triage_intake',
		'unblock_conflict', 'recovery_action', 'escalation_l3',
		'harness_improvement'
	));
