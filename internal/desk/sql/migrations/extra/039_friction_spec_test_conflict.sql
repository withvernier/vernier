ALTER TABLE agent_friction_report
	DROP CONSTRAINT IF EXISTS agent_friction_report_category_check;

ALTER TABLE agent_friction_report
	ADD CONSTRAINT agent_friction_report_category_check
		CHECK (category IN (
			'skill_unclear',
			'cli_ergonomics',
			'hook_false_positive',
			'path_conflict',
			'missing_context',
			'slow_tests',
			'env_tooling',
			'spec_ambiguity',
			'spec_test_conflict',
			'none'
		));
