ALTER TABLE coordinator_dispatch
	ADD COLUMN IF NOT EXISTS skill_sha text NOT NULL DEFAULT '';

ALTER TABLE run_telemetry
	ADD COLUMN IF NOT EXISTS cached_tokens bigint NOT NULL DEFAULT 0 CHECK (cached_tokens >= 0),
	ADD COLUMN IF NOT EXISTS cache_creation_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_creation_tokens >= 0),
	ADD COLUMN IF NOT EXISTS dispatch_id bigint NOT NULL DEFAULT 0 CHECK (dispatch_id >= 0),
	ADD COLUMN IF NOT EXISTS runner_profile text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS skill_sha text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS harness_event (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	occurred_at timestamptz NOT NULL DEFAULT now(),
	project_key text NOT NULL DEFAULT '',
	task_key text NOT NULL DEFAULT '',
	part_key text NOT NULL DEFAULT '',
	run_id bigint NOT NULL DEFAULT 0 CHECK (run_id >= 0),
	dispatch_id bigint NOT NULL DEFAULT 0 CHECK (dispatch_id >= 0),
	runner_profile text NOT NULL DEFAULT '',
	skill_sha text NOT NULL DEFAULT '',
	kind text NOT NULL CHECK (btrim(kind) <> ''),
	code text NOT NULL DEFAULT '',
	target text NOT NULL DEFAULT '',
	duration_ms bigint NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
	bytes bigint NOT NULL DEFAULT 0 CHECK (bytes >= 0),
	is_first_error boolean NOT NULL DEFAULT false,
	meta jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(meta) = 'object')
);

CREATE OR REPLACE VIEW agent_telemetry_event AS
SELECT
	id, occurred_at, project_key, task_key, part_key, run_id, dispatch_id,
	runner_profile, skill_sha, kind, code, target, duration_ms, bytes,
	is_first_error, meta
FROM harness_event;

CREATE INDEX IF NOT EXISTS idx_coordinator_dispatch_skill_sha
	ON coordinator_dispatch(skill_sha, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_run_telemetry_created_at
	ON run_telemetry(created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_run_telemetry_skill_sha
	ON run_telemetry(skill_sha, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_run_telemetry_runner_profile
	ON run_telemetry(runner_profile, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_harness_event_occurred_at
	ON harness_event(occurred_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_harness_event_kind_code
	ON harness_event(kind, code, occurred_at DESC);

CREATE INDEX IF NOT EXISTS idx_harness_event_skill_sha
	ON harness_event(skill_sha, occurred_at DESC);

CREATE INDEX IF NOT EXISTS idx_harness_event_task_part
	ON harness_event(task_key, part_key, occurred_at DESC);
