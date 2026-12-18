-- name: AutonomyGetSettings :one
SELECT id, autonomy_mode, audit_sample_pct, merge_veto_seconds, updated_at
FROM coordinator_settings
WHERE id = 1;

-- name: AutonomyUpdateSettings :one
UPDATE coordinator_settings
SET autonomy_mode = $1,
	audit_sample_pct = $2,
	merge_veto_seconds = $3,
	updated_at = now()
WHERE id = 1
RETURNING id, autonomy_mode, audit_sample_pct, merge_veto_seconds, updated_at;

-- name: AutonomyInsertDecision :exec
INSERT INTO decision (request_id, actor_id, verdict, reason)
VALUES ($1, $2, $3, $4);

-- name: AutonomyHasDecision :one
SELECT EXISTS (
	SELECT 1 FROM decision WHERE request_id = $1
);

-- name: AutonomyInsertAuditLog :one
INSERT INTO autonomy_audit_log (
	task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot
) VALUES (
	NULLIF(sqlc.arg(task_id)::text, '')::uuid,
	$1, $2, $3, $4,
	$5, $6, $7, $8, $9,
	$10, $11, $12, $13,
	$14, $15, $16, $17, $18,
	$19, $20
)
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at;

-- name: AutonomyGetAuditByID :one
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at
FROM autonomy_audit_log
WHERE id = $1;

-- name: AutonomyListAuditLog :many
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at
FROM autonomy_audit_log
ORDER BY id DESC
LIMIT $1;

-- name: AutonomyListPendingVetoes :many
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at
FROM autonomy_audit_log
WHERE status = 'veto_pending'
ORDER BY veto_until ASC, id ASC;

-- name: AutonomyListRecentL4 :many
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at
FROM autonomy_audit_log
WHERE stage = 'L4'
	AND status IN ('veto_pending', 'merged', 'vetoed', 'reverted', 'failed')
ORDER BY id DESC
LIMIT $1;

-- name: AutonomyMarkVetoed :one
UPDATE autonomy_audit_log
SET status = 'vetoed',
	action = 'vetoed',
	reason = CASE WHEN sqlc.arg(reason)::text <> '' THEN sqlc.arg(reason)::text ELSE reason END,
	updated_at = now()
WHERE id = $1 AND status = 'veto_pending'
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at;

-- name: AutonomyMarkMerged :one
UPDATE autonomy_audit_log
SET status = 'merged',
	action = 'auto_merged',
	pre_merge_sha = $2,
	merged_sha = $3,
	reason = $4,
	gate_snapshot = $5,
	updated_at = now()
WHERE id = $1 AND status = 'veto_pending'
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at;

-- name: AutonomyMarkFailed :one
UPDATE autonomy_audit_log
SET status = 'failed',
	reason = $2,
	updated_at = now()
WHERE id = $1 AND status = 'veto_pending'
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at;

-- name: AutonomyMarkReverted :one
UPDATE autonomy_audit_log
SET status = 'reverted',
	action = 'reverted',
	reverted_sha = $2,
	reason = CASE WHEN sqlc.arg(reason)::text <> '' THEN sqlc.arg(reason)::text ELSE reason END,
	updated_at = now()
WHERE id = $1 AND status = 'merged'
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at;

-- name: AutonomyGetPlanContext :one
SELECT r.task_id::text AS task_id,
	COALESCE(i.number, 0)::integer AS number,
	r.plan_rev,
	i.repo,
	i.branch
FROM review_request r
JOIN item i USING (task_id)
WHERE r.id = $1;

-- name: AutonomyGetSubmitContext :one
SELECT r.id,
	r.task_id::text AS task_id,
	COALESCE(i.number, 0)::integer AS number,
	r.plan_rev,
	COALESCE(r.part, '')::text AS part,
	i.repo,
	i.branch,
	r.commits,
	COALESCE(pp.required_checks, '{}'::text[]) AS required_checks,
	rr.profile AS risk_profile
FROM review_request r
JOIN item i USING (task_id)
LEFT JOIN plan_part pp
	ON pp.task_id = r.task_id AND pp.plan_rev = r.plan_rev AND pp.part = r.part
LEFT JOIN desk_result_risk rr ON rr.request_id = r.id
WHERE r.id = $1;

-- name: AutonomyListScenarioEvidence :many
SELECT scenario, required, status, code_sha, tree_sha, run_report
FROM review_scenario_evidence
WHERE request_id = $1
ORDER BY position ASC, id ASC;

-- name: AutonomyGetTestGuardOutcome :one
SELECT passed, waived_by_letter, findings_digest, evidence_ref
FROM test_guard_outcome
WHERE request_id = $1
ORDER BY id DESC
LIMIT 1;

-- name: AutonomyHasOpenL1Blocker :one
SELECT (
	EXISTS (
		SELECT 1
		FROM critical_request cr
		LEFT JOIN critical_decision cd ON cd.letter_id = cr.letter_id
		WHERE cr.task_id = sqlc.arg(task_id)::uuid
			AND COALESCE(cd.verdict, '') <> 'approve'
	) OR EXISTS (
		SELECT 1 FROM question q
		JOIN message_task mt ON mt.message_id = q.letter_id
		WHERE mt.task_id = sqlc.arg(task_id)::uuid AND q.answer IS NULL
	)
)::boolean AS has_blocker;

-- name: AutonomyHasTaskTaint :one
SELECT EXISTS (
	SELECT 1 FROM work_run
	WHERE task_id = sqlc.arg(task_id)::uuid
		AND tainted = true
		AND (ended_at IS NULL OR id = sqlc.arg(run_id)::bigint)
)::boolean AS tainted;

-- name: AutonomyListRunCheckOutcomes :many
SELECT DISTINCT ON (check_key) check_key, passed, tree_sha, code_sha
FROM run_check_outcome
WHERE run_id = $1
ORDER BY check_key, id DESC;
