ALTER TABLE coordinator_settings
	ADD COLUMN IF NOT EXISTS control_level text NOT NULL DEFAULT 'a0'
		CHECK (control_level IN ('a0', 'a1', 'a2', 'a4'));

ALTER TABLE coordinator_settings
	DROP CONSTRAINT IF EXISTS coordinator_settings_autonomy_mode_check;

ALTER TABLE coordinator_settings
	ADD CONSTRAINT coordinator_settings_autonomy_mode_check
		CHECK (autonomy_mode IN ('strict', 'a1', 'semi_auto', 'green_autopilot'));

UPDATE coordinator_settings
SET control_level = CASE autonomy_mode
	WHEN 'semi_auto' THEN 'a2'
	WHEN 'green_autopilot' THEN 'a4'
	WHEN 'a1' THEN 'a1'
	ELSE 'a0'
END
WHERE control_level = 'a0' AND autonomy_mode <> 'strict';

ALTER TABLE autonomy_audit_log
	DROP CONSTRAINT IF EXISTS autonomy_audit_log_stage_check;

UPDATE autonomy_audit_log
SET stage = CASE stage
	WHEN 'L0' THEN 'A0'
	WHEN 'L1' THEN 'A1'
	WHEN 'L2' THEN 'A2'
	WHEN 'L3' THEN 'A3'
	WHEN 'L4' THEN 'A4'
	ELSE stage
END
WHERE stage IN ('L0', 'L1', 'L2', 'L3', 'L4');

ALTER TABLE autonomy_audit_log
	ADD CONSTRAINT autonomy_audit_log_stage_check
		CHECK (stage IN ('A0', 'A1', 'A2', 'A3', 'A4', 'config'));

ALTER TABLE autonomy_audit_log
	DROP CONSTRAINT IF EXISTS autonomy_audit_log_action_check;

ALTER TABLE autonomy_audit_log
	ADD CONSTRAINT autonomy_audit_log_action_check
		CHECK (action IN (
			'auto_accept', 'auto_answer', 'escalated', 'audit_sample',
			'veto_queued', 'auto_merged', 'vetoed', 'reverted', 'overridden', 'config_change'
		));

ALTER TABLE autonomy_audit_log
	DROP CONSTRAINT IF EXISTS autonomy_audit_log_status_check;

ALTER TABLE autonomy_audit_log
	ADD CONSTRAINT autonomy_audit_log_status_check
		CHECK (status IN (
			'recorded', 'veto_pending', 'merged', 'vetoed', 'reverted', 'overridden', 'failed'
		));

ALTER TABLE autonomy_audit_log
	ADD COLUMN IF NOT EXISTS card_id bigint NOT NULL DEFAULT 0,
	ADD COLUMN IF NOT EXISTS followed_recommendation boolean,
	ADD COLUMN IF NOT EXISTS overridden_at timestamptz,
	ADD COLUMN IF NOT EXISTS override_reason text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS override_actor text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS autonomy_audit_log_card_idx
	ON autonomy_audit_log(card_id, id DESC)
	WHERE card_id > 0;

ALTER TABLE question
	ADD COLUMN IF NOT EXISTS recommended_option text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS recommend_reason text NOT NULL DEFAULT '',
	ADD COLUMN IF NOT EXISTS answered_by text NOT NULL DEFAULT '';

ALTER TABLE question
	DROP CONSTRAINT IF EXISTS question_recommended_option_check;

ALTER TABLE question
	ADD CONSTRAINT question_recommended_option_check
		CHECK (recommended_option = '' OR recommended_option = ANY(options));

ALTER TABLE coordinator_action_card
	DROP CONSTRAINT IF EXISTS coordinator_action_card_kind_check;

ALTER TABLE coordinator_action_card
	ADD CONSTRAINT coordinator_action_card_kind_check
		CHECK (kind IN (
			'dispatch_batch', 'plan_proposal', 'triage_intake',
			'unblock_conflict', 'recovery_action', 'escalation_l3', 'escalation_a3',
			'harness_improvement', 'gate_decision'
		));

ALTER TABLE coordinator_action_card
	DROP CONSTRAINT IF EXISTS coordinator_action_card_status_check;

ALTER TABLE coordinator_action_card
	ADD CONSTRAINT coordinator_action_card_status_check
		CHECK (status IN (
			'pending', 'accepted', 'rejected', 'edited', 'expired', 'superseded',
			'auto_executed', 'overridden'
		));

CREATE OR REPLACE FUNCTION validate_answer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	PERFORM FROM task WHERE id=(SELECT task_id FROM review_request WHERE id=NEW.request_id) FOR UPDATE;
	IF NOT EXISTS (
		SELECT FROM inbox
		WHERE id=NEW.request_id
			AND (
				reviewer=NEW.actor_id
				OR (reviewer='local' AND NEW.actor_id IN ('system:green_autopilot', 'coordinator:chief'))
			)
	)
	THEN RAISE EXCEPTION 'not current or not assigned'; END IF;
	RETURN NEW;
END $$;
