ALTER TABLE coordinator_settings
	ADD COLUMN IF NOT EXISTS chief_enabled boolean NOT NULL DEFAULT false,
	ADD COLUMN IF NOT EXISTS chief_profile text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS intake_profile text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS coalesce_window_ms integer NOT NULL DEFAULT 3000 CHECK (coalesce_window_ms BETWEEN 500 AND 60000),
	ADD COLUMN IF NOT EXISTS max_turns_per_session integer NOT NULL DEFAULT 20 CHECK (max_turns_per_session BETWEEN 1 AND 100),
	ADD COLUMN IF NOT EXISTS intervention_budget_pct integer NOT NULL DEFAULT 15 CHECK (intervention_budget_pct BETWEEN 5 AND 50);

CREATE TABLE IF NOT EXISTS coordinator_session (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	project_key text NOT NULL CHECK (btrim(project_key) <> ''),
	profile_id text NOT NULL CHECK (btrim(profile_id) <> ''),
	cli_session_id text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'compacted', 'closed', 'failed')),
	turn_count integer NOT NULL DEFAULT 0 CHECK (turn_count >= 0),
	tokens_in bigint NOT NULL DEFAULT 0 CHECK (tokens_in >= 0),
	tokens_out bigint NOT NULL DEFAULT 0 CHECK (tokens_out >= 0),
	compaction_summary text NOT NULL DEFAULT '',
	last_turn_at timestamptz,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS coordinator_session_active_uniq
	ON coordinator_session(project_key)
	WHERE status = 'active';

CREATE TABLE IF NOT EXISTS coordinator_turn (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	session_id bigint NOT NULL REFERENCES coordinator_session(id),
	trigger_batch_id text NOT NULL CHECK (btrim(trigger_batch_id) <> ''),
	trigger_kinds jsonb NOT NULL DEFAULT '[]'::jsonb,
	trigger_rev bigint NOT NULL DEFAULT 0,
	input_digest text NOT NULL CHECK (btrim(input_digest) <> ''),
	packet_bytes integer NOT NULL DEFAULT 0 CHECK (packet_bytes >= 0),
	status text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'completed', 'failed', 'timed_out', 'cancelled')),
	turn_summary text NOT NULL DEFAULT '',
	raw_output_blob_sha256 text NOT NULL DEFAULT '',
	error_message text NOT NULL DEFAULT '',
	started_at timestamptz NOT NULL DEFAULT now(),
	ended_at timestamptz,
	operator_instruction text NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS coordinator_turn_session_idx
	ON coordinator_turn(session_id, id DESC);

CREATE TABLE IF NOT EXISTS coordinator_action_card (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	turn_id bigint NOT NULL REFERENCES coordinator_turn(id),
	kind text NOT NULL CHECK (kind IN (
		'dispatch_batch', 'plan_proposal', 'triage_intake',
		'unblock_conflict', 'recovery_action', 'escalation_l3'
	)),
	priority integer NOT NULL DEFAULT 2 CHECK (priority BETWEEN 0 AND 3),
	risk_level text NOT NULL DEFAULT 'medium' CHECK (risk_level IN ('low', 'medium', 'high')),
	confidentiality text NOT NULL DEFAULT 'public' CHECK (confidentiality IN ('public', 'private')),
	dedupe_key text NOT NULL CHECK (btrim(dedupe_key) <> ''),
	state_digest text NOT NULL CHECK (btrim(state_digest) <> ''),
	task_key text NOT NULL DEFAULT '',
	part_key text NOT NULL DEFAULT '',
	title text NOT NULL CHECK (btrim(title) <> ''),
	summary text NOT NULL DEFAULT '',
	rationale jsonb NOT NULL DEFAULT '[]'::jsonb,
	proposed_action jsonb NOT NULL DEFAULT '{}'::jsonb,
	foil text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'pending' CHECK (status IN (
		'pending', 'accepted', 'rejected', 'edited', 'expired', 'superseded'
	)),
	decided_by text NOT NULL DEFAULT '',
	decided_at timestamptz,
	decision_note text NOT NULL DEFAULT '',
	expires_at timestamptz,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS coordinator_action_card_pending_dedupe_uniq
	ON coordinator_action_card(dedupe_key)
	WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS coordinator_action_card_status_idx
	ON coordinator_action_card(status, priority, id DESC);

CREATE TABLE IF NOT EXISTS coordinator_intake_job (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	source_kind text NOT NULL CHECK (source_kind IN ('eml', 'jira', 'mcp', 'external_ai', 'derived')),
	source_ref text NOT NULL CHECK (btrim(source_ref) <> ''),
	source_blob_sha256 text NOT NULL CHECK (btrim(source_blob_sha256) <> ''),
	input_digest text NOT NULL CHECK (btrim(input_digest) <> ''),
	integrity text NOT NULL DEFAULT 'untrusted' CHECK (integrity = 'untrusted'),
	confidentiality text NOT NULL DEFAULT 'public' CHECK (confidentiality IN ('public', 'private')),
	chunk_count integer NOT NULL DEFAULT 0 CHECK (chunk_count >= 0),
	status text NOT NULL DEFAULT 'queued' CHECK (status IN (
		'queued', 'mapping', 'reducing', 'completed', 'failed_validation', 'failed'
	)),
	intake_brief jsonb NOT NULL DEFAULT '{}'::jsonb,
	validation_error text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	completed_at timestamptz
);

CREATE INDEX IF NOT EXISTS coordinator_intake_job_status_idx
	ON coordinator_intake_job(status, id DESC);
