ALTER TABLE coordinator_settings
	DROP CONSTRAINT IF EXISTS coordinator_settings_wave_budget_check;

ALTER TABLE coordinator_settings
	ADD CONSTRAINT coordinator_settings_wave_budget_check
	CHECK (wave_budget >= 0 AND wave_budget <= 500);
