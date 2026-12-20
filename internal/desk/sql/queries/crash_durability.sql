-- name: CrashListInterruptedDispatchesForResume :many
SELECT d.id, d.task_id, d.task_key, d.task_title, d.part_key, d.plan_version, d.repo, d.priority,
	d.profile_id, d.holder, d.status, d.base_ref, d.stack_base_part, d.stack_base_branch, d.stack_base_sha,
	d.work_run_id, d.branch, d.worktree_path, d.pid, d.pgid, d.exit_code, d.log_path, d.error_message,
	d.trigger_event, d.trigger_rev, d.paths, d.created_at, d.started_at, d.last_activity_at, d.ended_at, d.updated_at,
	d.provider_session_id, d.interrupted_by_restart, d.skill_sha, d.resumed_by_dispatch_id
FROM coordinator_dispatch d
WHERE d.status = 'stopped'
	AND d.interrupted_by_restart = true
	AND d.resumed_by_dispatch_id IS NULL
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

-- name: CrashGetDispatchResumedBy :one
SELECT resumed_by_dispatch_id
FROM coordinator_dispatch
WHERE id = $1;

-- name: CrashClaimDispatchResume :one
UPDATE coordinator_dispatch
SET resumed_by_dispatch_id = $2,
	updated_at = now()
WHERE id = $1
	AND resumed_by_dispatch_id IS NULL
RETURNING id, resumed_by_dispatch_id;

-- name: CrashUpdateDispatchRunningProcess :exec
UPDATE coordinator_dispatch
SET pid = $2,
	pgid = $3,
	provider_session_id = '',
	last_activity_at = now(),
	updated_at = now()
WHERE id = $1 AND status IN ('queued', 'running', 'stalled');

-- name: CrashGetLastSynthesizedIntakeID :one
SELECT last_synthesized_intake_id
FROM coordinator_settings
WHERE id = 1;

-- name: CrashAdvanceLastSynthesizedIntakeID :one
UPDATE coordinator_settings
SET last_synthesized_intake_id = GREATEST(last_synthesized_intake_id, sqlc.arg(intake_id)::bigint),
	updated_at = now()
WHERE id = 1
RETURNING last_synthesized_intake_id;

-- name: CrashReconcileAllReservedCommands :execrows
UPDATE desk_commands
SET status = sqlc.arg(next_status)::text,
	error_text = sqlc.arg(error_text)::text,
	updated_at = now()
WHERE status = sqlc.arg(expected_status)::text;
