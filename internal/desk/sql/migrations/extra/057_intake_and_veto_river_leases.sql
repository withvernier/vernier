ALTER TABLE coordinator_intake_job
	ADD COLUMN IF NOT EXISTS claim_token uuid,
	ADD COLUMN IF NOT EXISTS claim_until timestamptz;

ALTER TABLE coordinator_intake_job
	DROP CONSTRAINT IF EXISTS coordinator_intake_job_claim_pair_check;

ALTER TABLE coordinator_intake_job
	ADD CONSTRAINT coordinator_intake_job_claim_pair_check
		CHECK ((claim_token IS NULL) = (claim_until IS NULL));

ALTER TABLE coordinator_intake_job
	DROP CONSTRAINT IF EXISTS coordinator_intake_job_claim_status_check;

ALTER TABLE coordinator_intake_job
	ADD CONSTRAINT coordinator_intake_job_claim_status_check
		CHECK (claim_token IS NULL OR status IN ('queued', 'mapping', 'reducing'));

CREATE INDEX IF NOT EXISTS coordinator_intake_job_lease_idx
	ON coordinator_intake_job (claim_until, id)
	WHERE status IN ('queued', 'mapping', 'reducing');

ALTER TABLE autonomy_audit_log
	ADD COLUMN IF NOT EXISTS claim_token uuid,
	ADD COLUMN IF NOT EXISTS claim_until timestamptz;

ALTER TABLE autonomy_audit_log
	DROP CONSTRAINT IF EXISTS autonomy_audit_log_claim_pair_check;

ALTER TABLE autonomy_audit_log
	ADD CONSTRAINT autonomy_audit_log_claim_pair_check
		CHECK ((claim_token IS NULL) = (claim_until IS NULL));

ALTER TABLE autonomy_audit_log
	DROP CONSTRAINT IF EXISTS autonomy_audit_log_claim_status_check;

ALTER TABLE autonomy_audit_log
	ADD CONSTRAINT autonomy_audit_log_claim_status_check
		CHECK (claim_token IS NULL OR status = 'veto_pending');

CREATE INDEX IF NOT EXISTS autonomy_audit_log_veto_lease_idx
	ON autonomy_audit_log (veto_until, claim_until, id)
	WHERE status = 'veto_pending';
