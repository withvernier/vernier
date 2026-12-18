CREATE TABLE IF NOT EXISTS context_zones(
	id bigserial PRIMARY KEY,
	zone text NOT NULL CHECK (zone IN ('confirmed','private','derived')),
	entity_type text NOT NULL,
	entity_key text NOT NULL,
	title text NOT NULL DEFAULT '',
	body text NOT NULL DEFAULT '',
	blob_sha256 text REFERENCES desk_blobs(sha256),
	metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	UNIQUE (zone, entity_type, entity_key)
);

CREATE TABLE IF NOT EXISTS run_telemetry(
	id bigserial PRIMARY KEY,
	run_id bigint NOT NULL DEFAULT 0,
	task_id text NOT NULL DEFAULT '',
	part text NOT NULL DEFAULT '',
	model text NOT NULL DEFAULT '',
	tokens_in bigint NOT NULL DEFAULT 0 CHECK (tokens_in >= 0),
	tokens_out bigint NOT NULL DEFAULT 0 CHECK (tokens_out >= 0),
	duration_ms bigint NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
	cost_usd double precision NOT NULL DEFAULT 0 CHECK (cost_usd >= 0),
	created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_context_zones_zone ON context_zones(zone, entity_type, entity_key);
CREATE INDEX IF NOT EXISTS idx_run_telemetry_task_run ON run_telemetry(task_id, run_id, created_at DESC);
