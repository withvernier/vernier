ALTER TABLE run_telemetry
	ADD COLUMN IF NOT EXISTS actor_kind text NOT NULL DEFAULT 'worker' CHECK (actor_kind IN ('worker', 'chief', 'intake', 'manual')),
	ADD COLUMN IF NOT EXISTS thinking_tokens bigint NOT NULL DEFAULT 0 CHECK (thinking_tokens >= 0),
	ADD COLUMN IF NOT EXISTS telemetry_status text NOT NULL DEFAULT 'unknown' CHECK (telemetry_status IN ('complete', 'partial', 'unreported', 'pre_launch_failed', 'interrupted', 'unknown')),
	ADD COLUMN IF NOT EXISTS ledger jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(ledger) = 'object');

CREATE UNIQUE INDEX IF NOT EXISTS idx_run_telemetry_dispatch_uniq
	ON run_telemetry(dispatch_id)
	WHERE dispatch_id > 0;

ALTER TABLE run_check_outcome
	ADD COLUMN IF NOT EXISTS command text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS facts_json jsonb;

CREATE TABLE IF NOT EXISTS desk_commit_fact_sheet (
	request_id bigint PRIMARY KEY REFERENCES review_request(id),
	sheet jsonb NOT NULL CHECK (jsonb_typeof(sheet) = 'object'),
	created_at timestamptz NOT NULL DEFAULT now()
);

CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON desk_commit_fact_sheet
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
