ALTER TABLE coordinator_dispatch
	ADD COLUMN IF NOT EXISTS resumed_by_dispatch_id bigint UNIQUE;

ALTER TABLE coordinator_settings
	ADD COLUMN IF NOT EXISTS last_synthesized_intake_id bigint NOT NULL DEFAULT 0 CHECK (last_synthesized_intake_id >= 0);
