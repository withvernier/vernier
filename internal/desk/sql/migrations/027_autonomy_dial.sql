ALTER TABLE coordinator_settings
	ADD COLUMN IF NOT EXISTS autonomy_mode text NOT NULL DEFAULT 'strict'
		CHECK (autonomy_mode IN ('strict', 'semi_auto', 'green_autopilot')),
	ADD COLUMN IF NOT EXISTS audit_sample_pct integer NOT NULL DEFAULT 10
		CHECK (audit_sample_pct >= 0 AND audit_sample_pct <= 50),
	ADD COLUMN IF NOT EXISTS merge_veto_seconds integer NOT NULL DEFAULT 15
		CHECK (merge_veto_seconds >= 0 AND merge_veto_seconds <= 60);

CREATE TABLE IF NOT EXISTS autonomy_audit_log (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	task_id uuid REFERENCES task(id),
	task_key text NOT NULL DEFAULT '',
	part_key text NOT NULL DEFAULT '',
	plan_version integer NOT NULL DEFAULT 0,
	request_id bigint NOT NULL DEFAULT 0,
	stage text NOT NULL CHECK (stage IN ('L2', 'L3', 'L4', 'config')),
	action text NOT NULL CHECK (action IN (
		'auto_accept', 'escalated', 'audit_sample',
		'veto_queued', 'auto_merged', 'vetoed', 'reverted', 'config_change'
	)),
	actor_id text NOT NULL DEFAULT 'system:green_autopilot',
	autonomy_mode text NOT NULL DEFAULT 'strict',
	risk_tier text NOT NULL DEFAULT '',
	audit_sampled boolean NOT NULL DEFAULT false,
	commit_sha text NOT NULL DEFAULT '',
	source_branch text NOT NULL DEFAULT '',
	target_branch text NOT NULL DEFAULT '',
	pre_merge_sha text NOT NULL DEFAULT '',
	merged_sha text NOT NULL DEFAULT '',
	reverted_sha text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'recorded' CHECK (status IN (
		'recorded', 'veto_pending', 'merged', 'vetoed', 'reverted', 'failed'
	)),
	veto_until timestamptz,
	reason text NOT NULL DEFAULT '',
	gate_snapshot jsonb NOT NULL DEFAULT '{}'::jsonb,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS autonomy_audit_log_status_idx
	ON autonomy_audit_log(status, veto_until, id DESC);

CREATE INDEX IF NOT EXISTS autonomy_audit_log_task_idx
	ON autonomy_audit_log(task_key, part_key, id DESC);

CREATE OR REPLACE FUNCTION validate_answer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	PERFORM FROM task WHERE id=(SELECT task_id FROM review_request WHERE id=NEW.request_id) FOR UPDATE;
	IF NOT EXISTS (
		SELECT FROM inbox
		WHERE id=NEW.request_id
			AND (reviewer=NEW.actor_id OR (reviewer='local' AND NEW.actor_id='system:green_autopilot'))
	)
	THEN RAISE EXCEPTION 'not current or not assigned'; END IF;
	RETURN NEW;
END $$;
