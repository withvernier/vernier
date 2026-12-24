-- Agent friction reports and Chief Coordinator triage queries

-- name: FrictionInsertReport :one
INSERT INTO agent_friction_report (
	project_key,
	task_key,
	part_key,
	run_id,
	runner_profile,
	skill_sha,
	category,
	severity,
	summary,
	suggestion,
	command_hint,
	corroboration_status,
	corroboration_note,
	corroborating_event_ids,
	status
)
VALUES (
	$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14::jsonb, $15
)
RETURNING
	id, created_at, project_key, task_key, part_key, run_id,
	runner_profile, skill_sha, category, severity, summary,
	suggestion, command_hint, corroboration_status, corroboration_note,
	corroborating_event_ids, status, resolved_card_id, updated_at;

-- name: FrictionGetReportByID :one
SELECT
	id, created_at, project_key, task_key, part_key, run_id,
	runner_profile, skill_sha, category, severity, summary,
	suggestion, command_hint, corroboration_status, corroboration_note,
	corroborating_event_ids, status, resolved_card_id, updated_at
FROM agent_friction_report
WHERE id = $1;

-- name: FrictionListReports :many
SELECT
	id, created_at, project_key, task_key, part_key, run_id,
	runner_profile, skill_sha, category, severity, summary,
	suggestion, command_hint, corroboration_status, corroboration_note,
	corroborating_event_ids, status, resolved_card_id, updated_at
FROM agent_friction_report
WHERE (sqlc.arg(status_filter)::text = '' OR status = sqlc.arg(status_filter)::text)
	AND (sqlc.arg(category_filter)::text = '' OR category = sqlc.arg(category_filter)::text)
	AND (sqlc.arg(severity_filter)::text = '' OR severity = sqlc.arg(severity_filter)::text)
	AND (sqlc.arg(task_key_filter)::text = '' OR UPPER(task_key) = UPPER(sqlc.arg(task_key_filter)::text))
	AND (sqlc.arg(corroboration_filter)::text = '' OR corroboration_status = sqlc.arg(corroboration_filter)::text)
	AND (sqlc.arg(skill_sha_filter)::text = '' OR skill_sha = sqlc.arg(skill_sha_filter)::text)
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: FrictionListOpenForPacket :many
SELECT
	id, created_at, project_key, task_key, part_key, run_id,
	runner_profile, skill_sha, category, severity, summary,
	suggestion, command_hint, corroboration_status, corroboration_note,
	corroborating_event_ids, status, resolved_card_id, updated_at
FROM agent_friction_report
WHERE status = 'open'
	AND category <> 'none'
ORDER BY
	CASE severity WHEN 'high' THEN 0 WHEN 'med' THEN 1 ELSE 2 END ASC,
	created_at DESC,
	id DESC
LIMIT $1;

-- name: FrictionMarkResolvedByCard :exec
UPDATE agent_friction_report
SET status = 'resolved',
	resolved_card_id = sqlc.arg(resolved_card_id),
	updated_at = now()
WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- name: FrictionListExternalBySource :many
-- The imported projection counts completed tests and successful explicit reverts
-- in total_steps. The counters cover observations beyond the retained turning points.
SELECT COALESCE(import_source, '') AS source,
	count(*) AS episodes,
	COALESCE(sum((import_trace->>'test_runs_failed')::bigint), 0)::bigint AS test_failures,
	COALESCE(sum((import_trace->>'total_steps')::bigint - (import_trace->>'test_runs')::bigint), 0)::bigint AS explicit_reverts
FROM coordinator_journal
WHERE kind = 'external_episode'
	AND import_project_id = sqlc.arg(project_id)::uuid
	AND import_observed_at >= sqlc.arg(since)::timestamptz
	AND import_observed_at <= sqlc.arg(until)::timestamptz
GROUP BY import_source
ORDER BY import_source;
