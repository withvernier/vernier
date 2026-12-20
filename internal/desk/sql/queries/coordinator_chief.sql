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
SELECT id, project_key, profile_id, cli_session_id, status,
	turn_count, tokens_in, tokens_out, compaction_summary,
	last_turn_at, created_at, updated_at
FROM coordinator_session
WHERE project_key = $1 AND status = 'active';

-- name: CoordinatorChiefGetSessionByID :one
SELECT id, project_key, profile_id, cli_session_id, status,
	turn_count, tokens_in, tokens_out, compaction_summary,
	last_turn_at, created_at, updated_at
FROM coordinator_session
WHERE id = $1;

-- name: CoordinatorChiefCreateSession :one
INSERT INTO coordinator_session (
	project_key, profile_id, cli_session_id, compaction_summary
)
VALUES ($1, $2, $3, $4)
RETURNING id, project_key, profile_id, cli_session_id, status,
	turn_count, tokens_in, tokens_out, compaction_summary,
	last_turn_at, created_at, updated_at;

-- name: CoordinatorChiefRecordSessionTurn :one
UPDATE coordinator_session
SET cli_session_id = CASE WHEN sqlc.arg(cli_session_id)::text <> '' THEN sqlc.arg(cli_session_id)::text ELSE cli_session_id END,
	turn_count = turn_count + 1,
	tokens_in = tokens_in + sqlc.arg(tokens_in_delta)::bigint,
	tokens_out = tokens_out + sqlc.arg(tokens_out_delta)::bigint,
	last_turn_at = now(),
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'active'
RETURNING id, project_key, profile_id, cli_session_id, status,
	turn_count, tokens_in, tokens_out, compaction_summary,
	last_turn_at, created_at, updated_at;

-- name: CoordinatorChiefCloseSession :one
UPDATE coordinator_session
SET status = $2,
	compaction_summary = CASE WHEN sqlc.arg(compaction_summary)::text <> '' THEN sqlc.arg(compaction_summary)::text ELSE compaction_summary END,
	updated_at = now()
WHERE id = $1
RETURNING id, project_key, profile_id, cli_session_id, status,
	turn_count, tokens_in, tokens_out, compaction_summary,
	last_turn_at, created_at, updated_at;

-- name: CoordinatorChiefListSessions :many
SELECT id, project_key, profile_id, cli_session_id, status,
	turn_count, tokens_in, tokens_out, compaction_summary,
	last_turn_at, created_at, updated_at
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
RETURNING id, session_id, trigger_batch_id, trigger_kinds, trigger_rev,
	input_digest, packet_bytes, status, turn_summary,
	raw_output_blob_sha256, error_message, started_at, ended_at, operator_instruction;

-- name: CoordinatorChiefFinishTurn :one
UPDATE coordinator_turn
SET status = $2,
	turn_summary = $3,
	raw_output_blob_sha256 = $4,
	error_message = $5,
	ended_at = now()
WHERE id = $1
RETURNING id, session_id, trigger_batch_id, trigger_kinds, trigger_rev,
	input_digest, packet_bytes, status, turn_summary,
	raw_output_blob_sha256, error_message, started_at, ended_at, operator_instruction;

-- name: CoordinatorChiefGetTurnByID :one
SELECT id, session_id, trigger_batch_id, trigger_kinds, trigger_rev,
	input_digest, packet_bytes, status, turn_summary,
	raw_output_blob_sha256, error_message, started_at, ended_at, operator_instruction
FROM coordinator_turn
WHERE id = $1;

-- name: CoordinatorChiefGetLatestCompletedTurn :one
SELECT t.id, t.session_id, t.trigger_batch_id, t.trigger_kinds, t.trigger_rev,
	t.input_digest, t.packet_bytes, t.status, t.turn_summary,
	t.raw_output_blob_sha256, t.error_message, t.started_at, t.ended_at, t.operator_instruction
FROM coordinator_turn t
JOIN coordinator_session s ON s.id = t.session_id
WHERE s.project_key = $1 AND t.status = 'completed'
ORDER BY t.id DESC
LIMIT 1;

-- name: CoordinatorChiefListTurnsBySession :many
SELECT id, session_id, trigger_batch_id, trigger_kinds, trigger_rev,
	input_digest, packet_bytes, status, turn_summary,
	raw_output_blob_sha256, error_message, started_at, ended_at, operator_instruction
FROM coordinator_turn
WHERE session_id = $1
ORDER BY id DESC
LIMIT $2;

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
RETURNING id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at;

-- name: CoordinatorCardGetByID :one
SELECT id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at
FROM coordinator_action_card
WHERE id = $1;

-- name: CoordinatorCardGetPendingByDedupeKey :one
SELECT id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at
FROM coordinator_action_card
WHERE dedupe_key = $1 AND status = 'pending';

-- name: CoordinatorCardList :many
SELECT id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at
FROM coordinator_action_card
WHERE (sqlc.arg(status_filter)::text = '' OR status = sqlc.arg(status_filter)::text)
	AND (sqlc.arg(kind_filter)::text = '' OR kind = sqlc.arg(kind_filter)::text)
	AND (sqlc.arg(task_key_filter)::text = '' OR task_key = sqlc.arg(task_key_filter)::text)
	AND (sqlc.arg(include_private)::boolean OR confidentiality = 'public')
ORDER BY priority ASC, id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: CoordinatorCardListByTurnIDs :many
SELECT id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at
FROM coordinator_action_card
WHERE turn_id = ANY(sqlc.arg(turn_ids)::bigint[])
ORDER BY turn_id ASC, priority ASC, id ASC;

-- name: CoordinatorCardListPendingPublic :many
SELECT id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at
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
RETURNING id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at;

-- name: CoordinatorCardMarkExpired :one
UPDATE coordinator_action_card
SET status = 'expired',
	updated_at = now()
WHERE id = $1 AND status = 'pending'
RETURNING id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at;

-- name: CoordinatorCardMarkAutoExecuted :one
UPDATE coordinator_action_card
SET status = 'auto_executed',
	decided_by = sqlc.arg(decided_by)::text,
	decided_at = now(),
	decision_note = sqlc.arg(decision_note)::text,
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'pending'
RETURNING id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at;

-- name: CoordinatorCardSetDecisionNote :one
UPDATE coordinator_action_card
SET decision_note = sqlc.arg(decision_note)::text,
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'pending'
RETURNING id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at;

-- name: CoordinatorCardMarkOverridden :one
UPDATE coordinator_action_card
SET status = 'overridden',
	decided_by = sqlc.arg(decided_by)::text,
	decided_at = now(),
	decision_note = sqlc.arg(decision_note)::text,
	updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND status = 'auto_executed'
RETURNING id, turn_id, kind, priority, risk_level, confidentiality,
	dedupe_key, state_digest, task_key, part_key,
	title, summary, rationale, proposed_action, foil,
	status, decided_by, decided_at, decision_note, expires_at,
	created_at, updated_at;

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
RETURNING id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at;

-- name: CoordinatorIntakeGetJobByID :one
SELECT id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at
FROM coordinator_intake_job
WHERE id = $1;

-- name: CoordinatorIntakeUpdateProgress :one
UPDATE coordinator_intake_job
SET status = $2,
	chunk_count = $3
WHERE id = $1
RETURNING id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at;

-- name: CoordinatorIntakeCompleteJob :one
UPDATE coordinator_intake_job
SET status = 'completed',
	chunk_count = $2,
	intake_brief = $3,
	validation_error = '',
	completed_at = now()
WHERE id = $1
RETURNING id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at;

-- name: CoordinatorIntakeFailJob :one
UPDATE coordinator_intake_job
SET status = $2,
	validation_error = $3,
	completed_at = now()
WHERE id = $1
RETURNING id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at;

-- name: CoordinatorIntakeListJobs :many
SELECT id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at
FROM coordinator_intake_job
WHERE (sqlc.arg(status_filter)::text = '' OR status = sqlc.arg(status_filter)::text)
	AND (sqlc.arg(include_private)::boolean OR confidentiality = 'public')
ORDER BY id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: CoordinatorIntakeListPublicCompletedSince :many
SELECT id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at
FROM coordinator_intake_job
WHERE status = 'completed'
	AND confidentiality = 'public'
	AND id > $1
ORDER BY id ASC
LIMIT $2;

-- name: CoordinatorListInterruptedDispatchesForResume :many
SELECT d.id, d.task_id, d.task_key, d.task_title, d.part_key, d.plan_version, d.repo, d.priority,
	d.profile_id, d.holder, d.status, d.base_ref, d.stack_base_part, d.stack_base_branch, d.stack_base_sha,
	d.work_run_id, d.branch, d.worktree_path, d.pid, d.pgid, d.exit_code, d.log_path, d.error_message,
	d.trigger_event, d.trigger_rev, d.paths, d.created_at, d.started_at, d.last_activity_at, d.ended_at, d.updated_at,
	d.provider_session_id, d.interrupted_by_restart, d.skill_sha, d.resumed_by_dispatch_id
FROM coordinator_dispatch d
WHERE d.status = 'stopped'
	AND d.interrupted_by_restart = true
	AND btrim(d.worktree_path) <> ''
	AND btrim(d.branch) <> ''
	AND btrim(d.provider_session_id) <> ''
	AND NOT EXISTS (
		SELECT 1
		FROM coordinator_dispatch newer
		WHERE newer.task_key = d.task_key
			AND newer.part_key = d.part_key
			AND newer.id > d.id
	)
ORDER BY d.priority ASC, d.id ASC;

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
RETURNING id, session_id, trigger_batch_id, trigger_kinds, trigger_rev,
	input_digest, packet_bytes, status, turn_summary,
	raw_output_blob_sha256, error_message, started_at, ended_at, operator_instruction;

-- name: CoordinatorIntakeRequeueOrphanedJobs :many
UPDATE coordinator_intake_job
SET status = 'queued',
	chunk_count = 0,
	validation_error = ''
WHERE status IN ('mapping', 'reducing')
RETURNING id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at;

-- name: CoordinatorIntakeListQueuedJobs :many
SELECT id, source_kind, source_ref, source_blob_sha256, input_digest,
	integrity, confidentiality, chunk_count, status,
	intake_brief, validation_error, created_at, completed_at
FROM coordinator_intake_job
WHERE status = 'queued'
ORDER BY id ASC
LIMIT $1;
