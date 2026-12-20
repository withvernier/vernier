ALTER TABLE coordinator_settings
	DROP CONSTRAINT IF EXISTS coordinator_settings_control_level_check;

ALTER TABLE coordinator_settings
	ADD CONSTRAINT coordinator_settings_control_level_check
		CHECK (control_level IN ('a0', 'a1', 'a2', 'a3', 'a4'));

ALTER TABLE coordinator_settings
	DROP CONSTRAINT IF EXISTS coordinator_settings_autonomy_mode_check;

ALTER TABLE coordinator_settings
	ADD CONSTRAINT coordinator_settings_autonomy_mode_check
		CHECK (autonomy_mode IN ('strict', 'a1', 'semi_auto', 'a3', 'green_autopilot'));
