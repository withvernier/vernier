ALTER TABLE coordinator_settings
	ADD COLUMN IF NOT EXISTS auto_stage text NOT NULL DEFAULT 'manual'
		CHECK (auto_stage IN ('manual', 'triage', 'review', 'merge')),
	ADD COLUMN IF NOT EXISTS max_auto_risk text NOT NULL DEFAULT 'low'
		CHECK (max_auto_risk IN ('low', 'standard', 'elevated', 'all')),
	ADD COLUMN IF NOT EXISTS merge_target_mode text NOT NULL DEFAULT 'main'
		CHECK (merge_target_mode IN ('main', 'shift_branch')),
	ADD COLUMN IF NOT EXISTS hedwig_policy text NOT NULL DEFAULT 'pause'
		CHECK (hedwig_policy IN ('off', 'warn', 'pause')),
	ADD COLUMN IF NOT EXISTS lease_until timestamptz;

UPDATE coordinator_settings
SET auto_stage = CASE control_level
		WHEN 'a1' THEN 'triage'
		WHEN 'a2' THEN 'review'
		WHEN 'a3' THEN 'review'
		WHEN 'a4' THEN 'merge'
		ELSE 'manual'
	END,
	max_auto_risk = CASE control_level
		WHEN 'a2' THEN 'standard'
		WHEN 'a3' THEN 'all'
		WHEN 'a4' THEN 'all'
		ELSE 'low'
	END
WHERE auto_stage = 'manual' AND max_auto_risk = 'low' AND control_level <> 'a0';
