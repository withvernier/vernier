-- name: CoordinatorEnsureSettings :exec
INSERT INTO coordinator_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

-- name: CoordinatorGetSettings :one
SELECT id, mode, max_parallel, wave_budget, wave_used, default_profile, pause_reason, paused_by_breaker, updated_at
FROM coordinator_settings
WHERE id = 1;

-- name: CoordinatorUpdateSettings :one
UPDATE coordinator_settings
SET mode = $1,
	max_parallel = $2,
	wave_budget = $3,
	wave_used = CASE WHEN sqlc.arg(reset_wave)::boolean THEN 0 ELSE wave_used END,
	default_profile = $4,
	pause_reason = $5,
	paused_by_breaker = $6,
	updated_at = now()
WHERE id = 1
RETURNING id, mode, max_parallel, wave_budget, wave_used, default_profile, pause_reason, paused_by_breaker, updated_at;

-- name: CoordinatorIncrementWaveUsed :one
UPDATE coordinator_settings
SET wave_used = wave_used + 1,
	updated_at = now()
WHERE id = 1
RETURNING id, mode, max_parallel, wave_budget, wave_used, default_profile, pause_reason, paused_by_breaker, updated_at;

-- name: CoordinatorSetPausedByBreaker :one
UPDATE coordinator_settings
SET mode = 'paused',
	pause_reason = $1,
	paused_by_breaker = true,
	updated_at = now()
WHERE id = 1
RETURNING id, mode, max_parallel, wave_budget, wave_used, default_profile, pause_reason, paused_by_breaker, updated_at;

-- name: CoordinatorUpsertPendingDispatch :one
INSERT INTO coordinator_dispatch (
	task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	trigger_event, trigger_rev, paths, status
)
VALUES (
	$1, $2, $3, $4, $5, $6, $7,
	$8, $9, $10, $11, $12,
	$13, $14, $15, 'pending_confirm'
)
ON CONFLICT (task_key, part_key)
WHERE status IN ('pending_confirm', 'queued', 'running', 'stalled')
DO UPDATE SET
	task_title = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.task_title ELSE coordinator_dispatch.task_title END,
	plan_version = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.plan_version ELSE coordinator_dispatch.plan_version END,
	priority = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.priority ELSE coordinator_dispatch.priority END,
	base_ref = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.base_ref ELSE coordinator_dispatch.base_ref END,
	stack_base_part = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.stack_base_part ELSE coordinator_dispatch.stack_base_part END,
	stack_base_branch = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.stack_base_branch ELSE coordinator_dispatch.stack_base_branch END,
	stack_base_sha = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.stack_base_sha ELSE coordinator_dispatch.stack_base_sha END,
	paths = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.paths ELSE coordinator_dispatch.paths END,
	trigger_event = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.trigger_event ELSE coordinator_dispatch.trigger_event END,
	trigger_rev = CASE WHEN coordinator_dispatch.status = 'pending_confirm' THEN EXCLUDED.trigger_rev ELSE coordinator_dispatch.trigger_rev END,
	updated_at = now()
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;

-- name: CoordinatorGetDispatchByID :one
SELECT id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id
FROM coordinator_dispatch
WHERE id = $1;

-- name: CoordinatorListDispatches :many
SELECT id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id
FROM coordinator_dispatch
ORDER BY
	CASE status
		WHEN 'stalled' THEN 0
		WHEN 'running' THEN 1
		WHEN 'queued' THEN 2
		WHEN 'pending_confirm' THEN 3
		ELSE 4
	END,
	CASE
		WHEN status IN ('stalled', 'running', 'queued', 'pending_confirm') THEN priority
		ELSE 0
	END ASC,
	id DESC
LIMIT $1;

-- name: CoordinatorListActiveDispatches :many
SELECT id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id
FROM coordinator_dispatch
WHERE status IN ('pending_confirm', 'queued', 'running', 'stalled')
ORDER BY priority ASC, id ASC;

-- name: CoordinatorListTerminalDispatchesWithOpenWorkRun :many
SELECT id, task_id, task_key, part_key, holder, status, work_run_id
FROM (
	SELECT DISTINCT ON (wr.id)
		cd.id,
		cd.task_id,
		cd.task_key,
		cd.part_key,
		cd.holder,
		cd.status,
		wr.id AS work_run_id
	FROM work_run wr
	JOIN coordinator_dispatch cd
		ON cd.status IN ('completed', 'failed', 'stopped', 'skipped')
		AND (
			(cd.work_run_id > 0 AND wr.id = cd.work_run_id)
			OR (
				cd.task_id IS NOT NULL
				AND btrim(cd.holder) <> ''
				AND wr.task_id = cd.task_id
				AND wr.part = cd.part_key
				AND wr.holder = cd.holder
			)
		)
	WHERE wr.ended_at IS NULL
		AND wr.parent_run_id IS NULL
		AND NOT EXISTS (
			SELECT 1
			FROM coordinator_dispatch active
			WHERE active.status IN ('pending_confirm', 'queued', 'running', 'stalled')
				AND (
					(active.work_run_id > 0 AND active.work_run_id = wr.id)
					OR (
						active.task_id IS NOT NULL
						AND btrim(active.holder) <> ''
						AND active.task_id = wr.task_id
						AND active.part_key = wr.part
						AND active.holder = wr.holder
					)
				)
		)
	ORDER BY wr.id ASC, (cd.work_run_id = wr.id) DESC, cd.id DESC
) orphans
ORDER BY id ASC, work_run_id ASC;

-- name: CoordinatorListOpenWorkRunsByTaskPartHolder :many
SELECT id
FROM work_run
WHERE task_id = sqlc.arg(task_id)::uuid
	AND part = sqlc.arg(part)::text
	AND holder = sqlc.arg(holder)::text
	AND btrim(holder) <> ''
	AND ended_at IS NULL
	AND parent_run_id IS NULL
ORDER BY id ASC;

-- name: CoordinatorHasSkippedForPlan :one
SELECT EXISTS (
	SELECT 1
	FROM coordinator_dispatch
	WHERE task_key = $1 AND part_key = $2 AND plan_version = $3 AND status = 'skipped'
);

-- name: CoordinatorCountFailedForPlan :one
SELECT count(*)
FROM coordinator_dispatch
WHERE task_key = $1 AND part_key = $2 AND plan_version = $3 AND status = 'failed';

-- name: CoordinatorCountRunningDispatches :one
SELECT count(*)::integer
FROM coordinator_dispatch
WHERE status IN ('queued', 'running', 'stalled');

-- name: CoordinatorApproveDispatch :one
UPDATE coordinator_dispatch
SET status = 'queued',
	profile_id = CASE WHEN sqlc.arg(profile_id)::text <> '' THEN sqlc.arg(profile_id)::text ELSE profile_id END,
	holder = CASE WHEN sqlc.arg(holder)::text <> '' THEN sqlc.arg(holder)::text ELSE holder END,
	updated_at = now()
WHERE id = $1 AND status = 'pending_confirm'
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;

-- name: CoordinatorSkipDispatch :one
UPDATE coordinator_dispatch
SET status = 'skipped',
	ended_at = now(),
	updated_at = now()
WHERE id = $1 AND status = 'pending_confirm'
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;

-- name: CoordinatorDeleteStalePending :exec
DELETE FROM coordinator_dispatch cd
WHERE cd.status = 'pending_confirm'
	AND NOT ((cd.task_key || ':' || cd.part_key) = ANY(sqlc.arg(keep_keys)::text[]))
	AND NOT EXISTS (
		SELECT 1
		FROM item i
		JOIN task t ON t.id = i.task_id
		LEFT JOIN task_plan_head h ON h.task_id = t.id
		JOIN desk_project dp ON dp.repo = i.repo
		WHERE i.task_id = cd.task_id
			AND t.closed_status IS NULL
			AND btrim(dp.active_branch) <> ''
			AND btrim(i.branch) <> ''
			AND i.branch <> dp.active_branch
			AND (
				t.kind <> 'work'
				OR h.task_id IS NULL
				OR h.current_verdict IS DISTINCT FROM 'approve'
				OR NOT EXISTS (
					SELECT 1
					FROM part_state_projection psp
					WHERE psp.task_id = t.id
						AND psp.active
				)
				OR EXISTS (
					SELECT 1
					FROM part_state_projection psp
					WHERE psp.task_id = t.id
						AND psp.active
						AND psp.state <> 'accepted'
				)
				OR EXISTS (
					SELECT 1
					FROM part_state_projection psp
					CROSS JOIN LATERAL unnest(psp.required_checks) AS k
					WHERE psp.task_id = t.id
						AND psp.active
						AND NOT COALESCE((
							SELECT o.passed
							FROM check_attempt a
							LEFT JOIN check_outcome o ON o.attempt_id = a.id
							WHERE a.request_id = psp.request_id
								AND a.check_key = k
							ORDER BY a.id DESC
							LIMIT 1
						), false)
				)
				OR EXISTS (
					SELECT 1
					FROM part_state_projection psp
					CROSS JOIN LATERAL jsonb_each_text(psp.target_branches) AS tb(key, value)
					WHERE psp.task_id = t.id
						AND psp.active
						AND NOT EXISTS (
							SELECT 1
							FROM git_proof g
							WHERE g.request_id = psp.request_id
								AND g.repo = tb.key
								AND g.branch = tb.value
								AND g.reviewed_commit = psp.commits ->> tb.key
						)
				)
			)
	);

-- name: CoordinatorDeletePendingForTaskPart :exec
DELETE FROM coordinator_dispatch
WHERE task_key = $1 AND part_key = $2 AND status = 'pending_confirm';

-- name: CoordinatorMarkDispatchRunning :one
UPDATE coordinator_dispatch
SET status = 'running',
	work_run_id = $2,
	branch = $3,
	worktree_path = $4,
	pid = $5,
	pgid = $6,
	log_path = $7,
	started_at = now(),
	last_activity_at = now(),
	updated_at = now()
WHERE id = $1 AND status IN ('queued', 'running', 'stalled')
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;

-- name: CoordinatorSetDispatchSessionID :exec
UPDATE coordinator_dispatch
SET provider_session_id = $2,
	updated_at = now()
WHERE id = $1 AND btrim($2) <> '' AND provider_session_id <> $2;

-- name: CoordinatorTouchDispatchActivity :exec
UPDATE coordinator_dispatch
SET last_activity_at = now(),
	status = CASE WHEN status = 'stalled' THEN 'running' ELSE status END,
	updated_at = now()
WHERE id = $1 AND status IN ('running', 'stalled');

-- name: CoordinatorMarkDispatchStalled :one
UPDATE coordinator_dispatch
SET status = 'stalled',
	updated_at = now()
WHERE id = $1 AND status = 'running'
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;

-- name: CoordinatorFinishDispatch :one
UPDATE coordinator_dispatch
SET status = $2,
	exit_code = $3,
	error_message = $4,
	ended_at = now(),
	updated_at = now()
WHERE id = $1
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;

-- name: CoordinatorMarkDispatchInterruptedByRestart :one
UPDATE coordinator_dispatch
SET status = 'stopped',
	exit_code = $2,
	error_message = $3,
	interrupted_by_restart = true,
	ended_at = now(),
	updated_at = now()
WHERE id = $1
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;

-- name: CoordinatorInsertQueuedRetry :one
INSERT INTO coordinator_dispatch (
	task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	trigger_event, trigger_rev, paths
)
VALUES (
	$1, $2, $3, $4, $5, $6, $7,
	$8, $9, 'queued', $10, $11, $12, $13,
	$14, $15, $16
)
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;

-- name: CoordinatorInsertQueuedResume :one
INSERT INTO coordinator_dispatch (
	task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	branch, worktree_path, provider_session_id,
	trigger_event, trigger_rev, paths
)
VALUES (
	$1, $2, $3, $4, $5, $6, $7,
	$8, $9, 'queued', $10, $11, $12, $13,
	$14, $15, $16,
	$17, $18, $19
)
RETURNING id, task_id, task_key, task_title, part_key, plan_version, repo, priority,
	profile_id, holder, status, base_ref, stack_base_part, stack_base_branch, stack_base_sha,
	work_run_id, branch, worktree_path, pid, pgid, exit_code, log_path, error_message,
	trigger_event, trigger_rev, paths, created_at, started_at, last_activity_at, ended_at, updated_at,
	provider_session_id, interrupted_by_restart, skill_sha, resumed_by_dispatch_id;
