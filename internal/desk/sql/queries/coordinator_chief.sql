-- name: CoordinatorChiefGetSettings :one
SELECT id, chief_enabled, chief_profile, intake_profile,
	coalesce_window_ms, max_turns_per_session, intervention_budget_pct, updated_at
FROM coordinator_settings
WHERE id = 1;

-- name: CoordinatorChiefUpdateSettings :one
UPDATE coordinator_settings
SET chief_enabled = $1,
	chief_profile = $2,
	intake_profile = $3,
	coalesce_window_ms = $4,
	max_turns_per_session = $5,
	intervention_budget_pct = $6,
	updated_at = now()
WHERE id = 1
RETURNING id, chief_enabled, chief_profile, intake_profile,
	coalesce_window_ms, max_turns_per_session, intervention_budget_pct, updated_at;

-- name: CoordinatorChiefGetActiveSession :one
SELECT *
FROM coordinator_session
WHERE project_key = $1 AND status = 'active';

-- name: CoordinatorChiefGetSessionByID :one
SELECT *
FROM coordinator_session
WHERE id = $1;

-- name: CoordinatorChiefCreateSession :one
INSERT INTO coordinator_session (
	project_key, profile_id, cli_session_id, compaction_summary
)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: CoordinatorChiefRecordSessionTurn :one
UPDATE coordinator_session
SET cli_session_id = CASE WHEN sqlc.arg(cli_session_id)::text <> '' THEN sqlc.arg(cli_session_id)::text ELSE cli_session_id END,
	turn_count = turn_count + 1,
	tokens_in = tokens_in + sqlc.arg(tokens_in_delta)::bigint,
	tokens_out = tokens_out + sqlc.arg(tokens_out_delta)::bigint,
	last_turn_at = now(),
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'active'
RETURNING *;

-- name: CoordinatorChiefCloseSession :one
UPDATE coordinator_session
SET status = $2,
	compaction_summary = CASE WHEN sqlc.arg(compaction_summary)::text <> '' THEN sqlc.arg(compaction_summary)::text ELSE compaction_summary END,
	updated_at = now()
WHERE id = $1
RETURNING *;

-- name: CoordinatorChiefListSessions :many
SELECT *
FROM coordinator_session
WHERE project_key = $1
ORDER BY id DESC
LIMIT $2;

-- name: CoordinatorChiefGetLatestCompactionSummary :one
SELECT compaction_summary
FROM coordinator_session
WHERE project_key = $1 AND compaction_summary <> ''
ORDER BY id DESC
LIMIT 1;

-- name: CoordinatorChiefInsertTurn :one
INSERT INTO coordinator_turn (
	session_id, trigger_batch_id, trigger_kinds, trigger_rev, input_digest, packet_bytes, operator_instruction
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: CoordinatorChiefFinishTurn :one
UPDATE coordinator_turn
SET status = $2,
	turn_summary = $3,
	raw_output_blob_sha256 = $4,
	error_message = $5,
	ended_at = now()
WHERE id = $1
RETURNING *;

-- name: CoordinatorChiefGetTurnByID :one
SELECT *
FROM coordinator_turn
WHERE id = $1;

-- name: CoordinatorChiefGetLatestCompletedTurn :one
SELECT t.*
FROM coordinator_turn t
JOIN coordinator_session s ON s.id = t.session_id
WHERE s.project_key = $1 AND t.status = 'completed'
ORDER BY t.id DESC
LIMIT 1;

-- name: CoordinatorChiefListTurnsBySession :many
SELECT *
FROM coordinator_turn
WHERE session_id = $1
ORDER BY id DESC
LIMIT $2;

-- name: CoordinatorChiefListTurnsBySessionBefore :many
SELECT *
FROM coordinator_turn
WHERE session_id = $1
	AND id < $2
ORDER BY id DESC
LIMIT $3;

-- name: CoordinatorChiefListTurnsBySessionAfter :many
SELECT *
FROM coordinator_turn
WHERE session_id = $1
	AND id > $2
ORDER BY id ASC
LIMIT $3;

-- name: CoordinatorCardSupersedePendingByDedupeKey :exec
UPDATE coordinator_action_card
SET status = 'superseded',
	updated_at = now()
WHERE dedupe_key = $1 AND status = 'pending';

-- name: CoordinatorCardInsert :one
INSERT INTO coordinator_action_card (
	turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil, expires_at
)
VALUES (
	$1, $2, $3, $4, $5,
	$6, $7, $8, $9,
	$10, $11, $12, $13, $14, $15
)
RETURNING *;

-- name: CoordinatorCardGetByID :one
SELECT *
FROM coordinator_action_card
WHERE id = $1;

-- name: CoordinatorCardGetPendingByDedupeKey :one
SELECT *
FROM coordinator_action_card
WHERE dedupe_key = $1 AND status = 'pending';

-- name: CoordinatorCardList :many
SELECT *
FROM coordinator_action_card
WHERE (sqlc.arg(status_filter)::text = '' OR status = sqlc.arg(status_filter)::text)
	AND (sqlc.arg(kind_filter)::text = '' OR kind = sqlc.arg(kind_filter)::text)
	AND (sqlc.arg(task_key_filter)::text = '' OR task_key = sqlc.arg(task_key_filter)::text)
	AND (sqlc.arg(include_private)::boolean OR confidentiality = 'public')
ORDER BY priority ASC, id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: CoordinatorCardListByTurnIDs :many
SELECT *
FROM coordinator_action_card
WHERE turn_id = ANY(sqlc.arg(turn_ids)::bigint[])
ORDER BY turn_id ASC, priority ASC, id ASC;

-- name: CoordinatorCardListPendingPublic :many
SELECT *
FROM coordinator_action_card
WHERE status = 'pending' AND confidentiality = 'public'
ORDER BY priority ASC, id DESC
LIMIT $1;

-- name: CoordinatorCardDecide :one
UPDATE coordinator_action_card
SET status = sqlc.arg(decision_status)::text,
	decided_by = sqlc.arg(decided_by)::text,
	decided_at = now(),
	decision_note = sqlc.arg(decision_note)::text,
	proposed_action = CASE WHEN sqlc.arg(has_override_action)::boolean THEN sqlc.arg(override_action)::jsonb ELSE proposed_action END,
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'pending'
RETURNING *;

-- name: CoordinatorCardMarkExpired :one
UPDATE coordinator_action_card
SET status = 'expired',
	updated_at = now()
WHERE id = $1 AND status = 'pending'
RETURNING *;

-- name: CoordinatorCardMarkAutoExecuted :one
UPDATE coordinator_action_card
SET status = 'auto_executed',
	decided_by = sqlc.arg(decided_by)::text,
	decided_at = now(),
	decision_note = sqlc.arg(decision_note)::text,
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'pending'
RETURNING *;

-- name: CoordinatorCardSetDecisionNote :one
UPDATE coordinator_action_card
SET decision_note = sqlc.arg(decision_note)::text,
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'pending'
RETURNING *;

-- name: CoordinatorCardMarkOverridden :one
UPDATE coordinator_action_card
SET status = 'overridden',
	decided_by = sqlc.arg(decided_by)::text,
	decided_at = now(),
	decision_note = sqlc.arg(decision_note)::text,
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'auto_executed'
RETURNING *;

-- name: CoordinatorCardExpireStale :exec
UPDATE coordinator_action_card
SET status = 'expired',
	updated_at = now()
WHERE status = 'pending'
	AND expires_at IS NOT NULL
	AND expires_at <= now();

-- name: CoordinatorCardCountByStatus :many
SELECT status, count(*)::integer AS total
FROM coordinator_action_card
GROUP BY status
ORDER BY status ASC;

-- name: CoordinatorIntakeInsertJob :one
INSERT INTO coordinator_intake_job (
	source_kind, source_ref, source_blob_sha256, input_digest, confidentiality
)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: CoordinatorIntakeGetJobByID :one
SELECT *
FROM coordinator_intake_job
WHERE id = $1;

-- name: CoordinatorIntakeUpdateProgress :one
UPDATE coordinator_intake_job
SET status = $2,
	chunk_count = $3
WHERE id = $1
RETURNING *;

-- name: CoordinatorIntakeCompleteJob :one
UPDATE coordinator_intake_job
SET status = 'completed',
	chunk_count = $2,
	intake_brief = $3,
	validation_error = '',
	claim_token = NULL,
	claim_until = NULL,
	completed_at = now()
WHERE id = $1
RETURNING *;

-- name: CoordinatorIntakeFailJob :one
UPDATE coordinator_intake_job
SET status = $2,
	validation_error = $3,
	claim_token = NULL,
	claim_until = NULL,
	completed_at = now()
WHERE id = $1
RETURNING *;

-- name: CoordinatorIntakeListJobs :many
SELECT *
FROM coordinator_intake_job
WHERE (sqlc.arg(status_filter)::text = '' OR status = sqlc.arg(status_filter)::text)
	AND (sqlc.arg(include_private)::boolean OR confidentiality = 'public')
ORDER BY id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: CoordinatorIntakeListPublicCompletedSince :many
SELECT *
FROM coordinator_intake_job
WHERE status = 'completed'
	AND confidentiality = 'public'
	AND id > $1
ORDER BY id ASC
LIMIT $2;

-- name: CoordinatorGetLatestDispatchForTaskPart :one
SELECT id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id
FROM coordinator_dispatch
WHERE task_key = $1 AND part_key = $2
ORDER BY id DESC
LIMIT 1;

-- name: CoordinatorChiefCancelOrphanedTurns :many
UPDATE coordinator_turn
SET status = 'cancelled',
	error_message = $1,
	ended_at = now()
WHERE status = 'running'
RETURNING *;

-- name: CoordinatorIntakeRequeueOrphanedJobs :many
UPDATE coordinator_intake_job
SET status = 'queued',
	chunk_count = 0,
	validation_error = '',
	claim_token = NULL,
	claim_until = NULL
WHERE status IN ('mapping', 'reducing')
RETURNING *;

-- name: CoordinatorIntakeListQueuedJobs :many
SELECT *
FROM coordinator_intake_job
WHERE status = 'queued'
ORDER BY id ASC
LIMIT $1;

-- name: CoordinatorIntakeClaimJob :one
WITH candidate AS (
	SELECT id
	FROM coordinator_intake_job
	WHERE id = sqlc.arg(id)::bigint
		AND (sqlc.arg(input_digest)::text = '' OR input_digest = sqlc.arg(input_digest)::text)
		AND status IN ('queued', 'mapping', 'reducing')
		AND (claim_token IS NULL OR claim_until <= clock_timestamp())
	FOR UPDATE SKIP LOCKED
)
UPDATE coordinator_intake_job AS j
SET status = 'queued',
	chunk_count = CASE WHEN j.status = 'queued' THEN j.chunk_count ELSE 0 END,
	validation_error = '',
	claim_token = gen_random_uuid(),
	claim_until = clock_timestamp() + make_interval(secs => sqlc.arg(lease_seconds)::integer)
FROM candidate
WHERE j.id = candidate.id
	AND sqlc.arg(lease_seconds)::integer > 0
RETURNING j.*;

-- name: CoordinatorIntakeRenewClaim :one
UPDATE coordinator_intake_job
SET claim_until = clock_timestamp() + make_interval(secs => sqlc.arg(lease_seconds)::integer)
WHERE id = sqlc.arg(id)::bigint
	AND status IN ('queued', 'mapping', 'reducing')
	AND claim_token = sqlc.arg(claim_token)::uuid
	AND claim_until > clock_timestamp()
	AND sqlc.arg(lease_seconds)::integer > 0
RETURNING *;

-- name: CoordinatorIntakeUpdateProgressClaimed :one
UPDATE coordinator_intake_job
SET status = sqlc.arg(status)::text,
	chunk_count = sqlc.arg(chunk_count)::integer
WHERE id = sqlc.arg(id)::bigint
	AND status IN ('queued', 'mapping', 'reducing')
	AND sqlc.arg(status)::text IN ('mapping', 'reducing')
	AND claim_token = sqlc.arg(claim_token)::uuid
	AND claim_until > clock_timestamp()
RETURNING *;

-- name: CoordinatorIntakeCompleteJobClaimed :one
UPDATE coordinator_intake_job
SET status = 'completed',
	chunk_count = sqlc.arg(chunk_count)::integer,
	intake_brief = sqlc.arg(intake_brief)::jsonb,
	validation_error = '',
	claim_token = NULL,
	claim_until = NULL,
	completed_at = clock_timestamp()
WHERE id = sqlc.arg(id)::bigint
	AND status IN ('queued', 'mapping', 'reducing')
	AND claim_token = sqlc.arg(claim_token)::uuid
	AND claim_until > clock_timestamp()
RETURNING *;

-- name: CoordinatorIntakeFailJobClaimed :one
UPDATE coordinator_intake_job
SET status = sqlc.arg(status)::text,
	validation_error = sqlc.arg(validation_error)::text,
	claim_token = NULL,
	claim_until = NULL,
	completed_at = clock_timestamp()
WHERE id = sqlc.arg(id)::bigint
	AND status IN ('queued', 'mapping', 'reducing')
	AND sqlc.arg(status)::text IN ('failed', 'failed_validation')
	AND claim_token = sqlc.arg(claim_token)::uuid
	AND claim_until > clock_timestamp()
RETURNING *;

-- name: CoordinatorIntakeReleaseClaim :one
UPDATE coordinator_intake_job
SET status = 'queued',
	chunk_count = 0,
	claim_token = NULL,
	claim_until = NULL
WHERE id = sqlc.arg(id)::bigint
	AND status IN ('queued', 'mapping', 'reducing')
	AND claim_token = sqlc.arg(claim_token)::uuid
RETURNING *;

-- name: CoordinatorIntakeReleaseExpiredClaims :many
WITH expired AS (
	SELECT id
	FROM coordinator_intake_job
	WHERE status IN ('queued', 'mapping', 'reducing')
		AND claim_token IS NOT NULL
		AND claim_until <= clock_timestamp()
	ORDER BY claim_until ASC, id ASC
	LIMIT sqlc.arg(row_limit)::integer
	FOR UPDATE SKIP LOCKED
)
UPDATE coordinator_intake_job AS j
SET status = 'queued',
	chunk_count = 0,
	validation_error = '',
	claim_token = NULL,
	claim_until = NULL
FROM expired
WHERE j.id = expired.id
RETURNING j.*;

-- name: CoordinatorIntakeListReconcilableJobs :many
SELECT *
FROM coordinator_intake_job
WHERE status IN ('queued', 'mapping', 'reducing')
	AND (claim_token IS NULL OR claim_until <= clock_timestamp())
ORDER BY id ASC
LIMIT sqlc.arg(row_limit)::integer;

-- name: CoordinatorChiefListIntentDriftScope :many
-- Use the latest presented revision and, for A2, its exact pending request.
SELECT i.task_id::text AS task_id, i.repo, p.plan_rev, pp.part,
       (CASE WHEN ds.paths IS NULL THEN '[]'::jsonb
             WHEN octet_length(ds.paths::text) <= 8192 THEN ds.paths END)::jsonb AS paths,
       (CASE WHEN octet_length(pp.required_checks::text) <= 8192
             THEN pp.required_checks END)::text[] AS required_checks
FROM item i
JOIN task t ON t.id = i.task_id
JOIN current_plan p ON p.task_id = i.task_id
JOIN plan_part pp ON (pp.task_id, pp.plan_rev) = (p.task_id, p.plan_rev)
LEFT JOIN desk_scope ds ON (ds.task_id, ds.plan_rev, ds.part) = (pp.task_id, pp.plan_rev, pp.part)
  AND pp.target_branches ? i.repo
WHERE i.number = sqlc.arg(task_number)::bigint AND i.repo <> '' AND t.kind = 'work' AND t.closed_status IS NULL
  AND (sqlc.arg(request_id)::bigint = 0 OR (p.request_id = sqlc.arg(request_id) AND p.verdict IS NULL))
ORDER BY length(pp.part), pp.part
LIMIT sqlc.arg(row_limit)::integer;

-- name: CoordinatorChiefIsIntentDriftScopeCurrent :one
SELECT EXISTS (
    SELECT FROM current_plan p JOIN task t ON t.id = p.task_id
    WHERE p.task_id = sqlc.arg(task_id)::text::uuid
      AND p.plan_rev = sqlc.arg(plan_rev) AND t.closed_status IS NULL
      AND (sqlc.arg(request_id)::bigint = 0 OR (p.request_id = sqlc.arg(request_id) AND p.verdict IS NULL))
);
