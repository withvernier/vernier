ALTER TABLE coordinator_dispatch
	ADD COLUMN IF NOT EXISTS provider_session_id text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS interrupted_by_restart boolean NOT NULL DEFAULT false;
