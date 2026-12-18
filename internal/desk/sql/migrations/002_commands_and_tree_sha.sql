CREATE TABLE IF NOT EXISTS desk_commands(
	command_id text PRIMARY KEY,
	actor text NOT NULL,
	operation text NOT NULL,
	request_sha256 text NOT NULL,
	status text NOT NULL CHECK (status IN ('reserved','succeeded','failed','uncertain')),
	result_json jsonb,
	error_text text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE run_check_outcome ADD COLUMN IF NOT EXISTS tree_sha text NOT NULL DEFAULT '';

ALTER TABLE review_scenario_evidence ADD COLUMN IF NOT EXISTS tree_sha text NOT NULL DEFAULT '';
