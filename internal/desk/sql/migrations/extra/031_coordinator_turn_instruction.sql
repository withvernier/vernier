ALTER TABLE coordinator_turn
	ADD COLUMN IF NOT EXISTS operator_instruction text NOT NULL DEFAULT '';
