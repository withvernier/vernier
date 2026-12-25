-- name: AutonomyGetSettings :one
SELECT id, control_level, autonomy_mode, audit_sample_pct, merge_veto_seconds, chief_enabled, updated_at,
	auto_stage, max_auto_risk, merge_target_mode, hedwig_policy, lease_until
FROM coordinator_settings
WHERE id = 1;

-- name: AutonomyUpdateSettings :one
UPDATE coordinator_settings
SET control_level = $1,
	autonomy_mode = $2,
	audit_sample_pct = $3,
	merge_veto_seconds = $4,
	auto_stage = $5,
	max_auto_risk = $6,
	merge_target_mode = $7,
	hedwig_policy = $8,
	lease_until = $9,
	updated_at = now()
WHERE id = 1
RETURNING id, control_level, autonomy_mode, audit_sample_pct, merge_veto_seconds, chief_enabled, updated_at,
	auto_stage, max_auto_risk, merge_target_mode, hedwig_policy, lease_until;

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
	reason, gate_snapshot, card_id, followed_recommendation
) VALUES (
	NULLIF(sqlc.arg(task_id)::text, '')::uuid,
	$1, $2, $3, $4,
	$5, $6, $7, $8, $9,
	$10, $11, $12, $13,
	$14, $15, $16, $17, $18,
	$19, $20, $21, $22
)
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyGetAuditByID :one
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until
FROM autonomy_audit_log
WHERE id = $1;

-- name: AutonomyGetAuditByCardID :one
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until
FROM autonomy_audit_log
WHERE card_id = $1
ORDER BY id DESC
LIMIT 1;

-- name: AutonomyListAuditLog :many
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until
FROM autonomy_audit_log
ORDER BY id DESC
LIMIT $1;

-- name: AutonomyListPendingVetoes :many
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until
FROM autonomy_audit_log
WHERE status = 'veto_pending'
ORDER BY veto_until ASC, id ASC;

-- name: AutonomyListRecentA4 :many
SELECT id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until
FROM autonomy_audit_log
WHERE stage = 'A4'
	AND status IN ('veto_pending', 'merged', 'vetoed', 'reverted', 'overridden', 'failed')
ORDER BY id DESC
LIMIT $1;

-- name: AutonomyCalibrationCounts :one
SELECT
	count(*) FILTER (
		WHERE stage IN ('A1', 'A2', 'A4')
			AND (action IN ('auto_accept', 'auto_answer', 'auto_merged', 'overridden') OR overridden_at IS NOT NULL)
	)::integer AS delegated_count,
	count(*) FILTER (
		WHERE stage IN ('A1', 'A2', 'A4')
			AND (overridden_at IS NOT NULL OR status = 'overridden' OR action = 'overridden')
	)::integer AS override_count,
	count(*) FILTER (
		WHERE stage = 'A1'
			AND (action IN ('auto_accept', 'auto_answer', 'overridden') OR overridden_at IS NOT NULL)
			AND followed_recommendation IS TRUE
	)::integer AS a1_followed_count,
	count(*) FILTER (
		WHERE stage = 'A1'
			AND (action IN ('auto_accept', 'auto_answer', 'overridden') OR overridden_at IS NOT NULL)
	)::integer AS a1_total_count
FROM autonomy_audit_log;

-- name: AutonomyMarkVetoed :one
UPDATE autonomy_audit_log
SET status = 'vetoed',
	action = 'vetoed',
	reason = CASE WHEN sqlc.arg(reason)::text <> '' THEN sqlc.arg(reason)::text ELSE reason END,
	claim_token = NULL,
	claim_until = NULL,
	updated_at = now()
WHERE id = $1 AND status = 'veto_pending'
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyMarkMerged :one
UPDATE autonomy_audit_log
SET status = 'merged',
	action = 'auto_merged',
	pre_merge_sha = $2,
	merged_sha = $3,
	reason = $4,
	gate_snapshot = $5,
	claim_token = NULL,
	claim_until = NULL,
	updated_at = now()
WHERE id = $1 AND status = 'veto_pending'
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyMarkFailed :one
UPDATE autonomy_audit_log
SET status = 'failed',
	reason = $2,
	claim_token = NULL,
	claim_until = NULL,
	updated_at = now()
WHERE id = $1 AND status = 'veto_pending'
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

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
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyMarkOverridden :one
UPDATE autonomy_audit_log
SET status = 'overridden',
	overridden_at = now(),
	override_reason = $2,
	override_actor = $3,
	claim_token = NULL,
	claim_until = NULL,
	updated_at = now()
WHERE id = $1
	AND overridden_at IS NULL
	AND stage <> 'config'
RETURNING id, task_id, task_key, part_key, plan_version, request_id,
	stage, action, actor_id, autonomy_mode, risk_tier,
	audit_sampled, commit_sha, source_branch, target_branch,
	pre_merge_sha, merged_sha, reverted_sha, status, veto_until,
	reason, gate_snapshot, created_at, updated_at,
	card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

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

-- name: AutonomyHasOpenA1Blocker :one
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

-- name: AutonomyGetQuestionContext :one
SELECT q.letter_id,
	q.plan_rev,
	q.options,
	COALESCE(q.answer, '')::text AS answer,
	q.recommended_option,
	q.recommend_reason,
	l.private,
	l.title,
	mt.task_id::text AS task_id,
	COALESCE(i.number, 0)::integer AS task_number,
	COALESCE(cp.plan_rev, 0)::integer AS current_plan_rev,
	COALESCE(mp.integrity, CASE WHEN m.account = 'maildir' THEN 'untrusted' ELSE 'trusted' END)::text AS integrity,
	(m.account = 'maildir')::boolean AS imported
FROM question q
JOIN letter l ON l.id = q.letter_id
JOIN message m ON m.id = q.letter_id
JOIN message_task mt ON mt.message_id = q.letter_id
JOIN item i ON i.task_id = mt.task_id
LEFT JOIN current_plan cp ON cp.task_id = mt.task_id
LEFT JOIN message_provenance mp ON mp.message_id = q.letter_id
WHERE q.letter_id = $1;

-- name: AutonomyGetProposalContext :one
SELECT l.id,
	l.status,
	l.private,
	l.title,
	l.body,
	COALESCE(mp.integrity, CASE WHEN m.account = 'maildir' THEN 'untrusted' ELSE 'trusted' END)::text AS integrity,
	(m.account = 'maildir')::boolean AS imported,
	EXISTS (SELECT 1 FROM question q WHERE q.letter_id = l.id)::boolean AS is_question,
	EXISTS (SELECT 1 FROM critical_request cr WHERE cr.letter_id = l.id)::boolean AS is_critical
FROM letter l
JOIN message m ON m.id = l.id
LEFT JOIN message_provenance mp ON mp.message_id = l.id
WHERE l.id = $1;

-- name: AutonomyListTaskPlanPaths :many
SELECT COALESCE(ds.paths, '[]'::jsonb) AS paths
FROM current_plan cp
JOIN desk_scope ds ON ds.task_id = cp.task_id AND ds.plan_rev = cp.plan_rev
WHERE cp.task_id = sqlc.arg(task_id)::uuid;

-- name: AutonomyListPlanPathsByRequest :many
SELECT COALESCE(ds.paths, '[]'::jsonb) AS paths
FROM review_request r
JOIN desk_scope ds ON ds.task_id = r.task_id AND ds.plan_rev = r.plan_rev
WHERE r.id = $1;

-- name: AutonomyGetRunByRequest :one
SELECT u.id,
	u.base_sha,
	COALESCE(b.paths, '[]'::jsonb) AS paths
FROM work_run u
LEFT JOIN desk_scope b
	ON b.task_id = u.task_id AND b.plan_rev = u.plan_rev AND b.part = u.part
WHERE u.request_id = sqlc.arg(request_id)::bigint
LIMIT 1;

-- name: AutonomyGetPartScopePaths :one
SELECT COALESCE(paths, '[]'::jsonb) AS paths
FROM desk_scope
WHERE task_id = sqlc.arg(task_id)::uuid
	AND plan_rev = sqlc.arg(plan_rev)::integer
	AND part = sqlc.arg(part)::text
LIMIT 1;

-- name: AutonomyListApprovedSubmitsByCommit :many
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
JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
LEFT JOIN plan_part pp
	ON pp.task_id = r.task_id AND pp.plan_rev = r.plan_rev AND pp.part = r.part
LEFT JOIN desk_result_risk rr ON rr.request_id = r.id
WHERE r.part IS NOT NULL
	AND i.repo = sqlc.arg(repo)::text
	AND r.commits ->> sqlc.arg(repo)::text = sqlc.arg(commit_sha)::text
ORDER BY r.id DESC;

-- name: AutonomyGetProjectBaseBranch :one
SELECT base_branch
FROM desk_project
WHERE repo = $1
LIMIT 1;

-- name: AutonomyClaimDueVeto :one
WITH candidate AS (
	SELECT id
	FROM autonomy_audit_log
	WHERE id = sqlc.arg(id)::bigint
		AND status = 'veto_pending'
		AND (veto_until IS NULL OR veto_until <= clock_timestamp())
		AND (claim_token IS NULL OR claim_until <= clock_timestamp())
	FOR UPDATE SKIP LOCKED
)
UPDATE autonomy_audit_log AS a
SET claim_token = gen_random_uuid(),
	claim_until = clock_timestamp() + make_interval(secs => sqlc.arg(lease_seconds)::integer),
	updated_at = clock_timestamp()
FROM candidate
WHERE a.id = candidate.id
	AND sqlc.arg(lease_seconds)::integer > 0
RETURNING a.id, a.task_id, a.task_key, a.part_key, a.plan_version, a.request_id, a.stage, a.action, a.actor_id, a.autonomy_mode, a.risk_tier, a.audit_sampled, a.commit_sha, a.source_branch, a.target_branch, a.pre_merge_sha, a.merged_sha, a.reverted_sha, a.status, a.veto_until, a.reason, a.gate_snapshot, a.created_at, a.updated_at, a.card_id, a.followed_recommendation, a.overridden_at, a.override_reason, a.override_actor, a.claim_token, a.claim_until;

-- name: AutonomyRenewVetoClaim :one
UPDATE autonomy_audit_log
SET claim_until = clock_timestamp() + make_interval(secs => sqlc.arg(lease_seconds)::integer),
	updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::bigint
	AND status = 'veto_pending'
	AND claim_token = sqlc.arg(claim_token)::uuid
	AND claim_until > clock_timestamp()
	AND sqlc.arg(lease_seconds)::integer > 0
RETURNING id, task_id, task_key, part_key, plan_version, request_id, stage, action, actor_id, autonomy_mode, risk_tier, audit_sampled, commit_sha, source_branch, target_branch, pre_merge_sha, merged_sha, reverted_sha, status, veto_until, reason, gate_snapshot, created_at, updated_at, card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyMarkMergedClaimed :one
UPDATE autonomy_audit_log
SET status = 'merged',
	action = 'auto_merged',
	pre_merge_sha = sqlc.arg(pre_merge_sha)::text,
	merged_sha = sqlc.arg(merged_sha)::text,
	reason = sqlc.arg(reason)::text,
	gate_snapshot = sqlc.arg(gate_snapshot)::jsonb,
	claim_token = NULL,
	claim_until = NULL,
	updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::bigint
	AND status = 'veto_pending'
	AND claim_token = sqlc.arg(claim_token)::uuid
	AND claim_until > clock_timestamp()
RETURNING id, task_id, task_key, part_key, plan_version, request_id, stage, action, actor_id, autonomy_mode, risk_tier, audit_sampled, commit_sha, source_branch, target_branch, pre_merge_sha, merged_sha, reverted_sha, status, veto_until, reason, gate_snapshot, created_at, updated_at, card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyMarkVetoedClaimed :one
UPDATE autonomy_audit_log
SET status = 'vetoed',
	action = 'vetoed',
	reason = CASE WHEN sqlc.arg(reason)::text <> '' THEN sqlc.arg(reason)::text ELSE reason END,
	claim_token = NULL,
	claim_until = NULL,
	updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::bigint
	AND status = 'veto_pending'
	AND claim_token = sqlc.arg(claim_token)::uuid
	AND claim_until > clock_timestamp()
RETURNING id, task_id, task_key, part_key, plan_version, request_id, stage, action, actor_id, autonomy_mode, risk_tier, audit_sampled, commit_sha, source_branch, target_branch, pre_merge_sha, merged_sha, reverted_sha, status, veto_until, reason, gate_snapshot, created_at, updated_at, card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyMarkFailedClaimed :one
UPDATE autonomy_audit_log
SET status = 'failed',
	reason = sqlc.arg(reason)::text,
	claim_token = NULL,
	claim_until = NULL,
	updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::bigint
	AND status = 'veto_pending'
	AND claim_token = sqlc.arg(claim_token)::uuid
	AND claim_until > clock_timestamp()
RETURNING id, task_id, task_key, part_key, plan_version, request_id, stage, action, actor_id, autonomy_mode, risk_tier, audit_sampled, commit_sha, source_branch, target_branch, pre_merge_sha, merged_sha, reverted_sha, status, veto_until, reason, gate_snapshot, created_at, updated_at, card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyReleaseVetoClaim :one
UPDATE autonomy_audit_log
SET claim_token = NULL,
	claim_until = NULL,
	updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::bigint
	AND status = 'veto_pending'
	AND claim_token = sqlc.arg(claim_token)::uuid
RETURNING id, task_id, task_key, part_key, plan_version, request_id, stage, action, actor_id, autonomy_mode, risk_tier, audit_sampled, commit_sha, source_branch, target_branch, pre_merge_sha, merged_sha, reverted_sha, status, veto_until, reason, gate_snapshot, created_at, updated_at, card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until;

-- name: AutonomyReleaseExpiredVetoClaims :many
WITH expired AS (
	SELECT id
	FROM autonomy_audit_log
	WHERE status = 'veto_pending'
		AND claim_token IS NOT NULL
		AND claim_until <= clock_timestamp()
	ORDER BY claim_until ASC, id ASC
	LIMIT sqlc.arg(row_limit)::integer
	FOR UPDATE SKIP LOCKED
)
UPDATE autonomy_audit_log AS a
SET claim_token = NULL,
	claim_until = NULL,
	updated_at = clock_timestamp()
FROM expired
WHERE a.id = expired.id
RETURNING a.id, a.task_id, a.task_key, a.part_key, a.plan_version, a.request_id, a.stage, a.action, a.actor_id, a.autonomy_mode, a.risk_tier, a.audit_sampled, a.commit_sha, a.source_branch, a.target_branch, a.pre_merge_sha, a.merged_sha, a.reverted_sha, a.status, a.veto_until, a.reason, a.gate_snapshot, a.created_at, a.updated_at, a.card_id, a.followed_recommendation, a.overridden_at, a.override_reason, a.override_actor, a.claim_token, a.claim_until;

-- name: AutonomyListReconcilableVetoes :many
SELECT id, task_id, task_key, part_key, plan_version, request_id, stage, action, actor_id, autonomy_mode, risk_tier, audit_sampled, commit_sha, source_branch, target_branch, pre_merge_sha, merged_sha, reverted_sha, status, veto_until, reason, gate_snapshot, created_at, updated_at, card_id, followed_recommendation, overridden_at, override_reason, override_actor, claim_token, claim_until
FROM autonomy_audit_log
WHERE status = 'veto_pending'
	AND (claim_token IS NULL OR claim_until <= clock_timestamp())
ORDER BY veto_until ASC NULLS FIRST, id ASC
LIMIT sqlc.arg(row_limit)::integer;
