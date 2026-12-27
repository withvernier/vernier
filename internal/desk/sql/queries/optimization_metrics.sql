-- Optimization metrics, harness telemetry events, Prometheus PG17 aggregates, and OTel export queries

-- name: MetricsSetDispatchSkillSHA :exec
UPDATE coordinator_dispatch
SET skill_sha = $2, updated_at = now()
WHERE id = $1 AND btrim($2) <> '';

-- name: MetricsMarkTelemetryInterrupted :execrows
UPDATE run_telemetry
SET status = sqlc.arg(status), duration_ms = GREATEST(duration_ms, sqlc.arg(duration_ms)),
	run_id = COALESCE(NULLIF(sqlc.arg(run_id)::bigint, 0), run_id)
WHERE dispatch_id = sqlc.arg(dispatch_id) AND status IN ('running', 'stopped') AND telemetry_status = 'partial';

-- name: MetricsInsertRunTelemetry :one
INSERT INTO run_telemetry (
	run_id, task_id, part, model,
	tokens_in, tokens_out, cached_tokens, cache_creation_tokens,
	duration_ms, cost_usd, dispatch_id, runner_profile, skill_sha, status,
	actor_kind, thinking_tokens, telemetry_status, ledger
) VALUES (
	$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14,
	COALESCE(NULLIF(btrim(sqlc.arg(actor_kind)::text), ''), 'worker'),
	GREATEST(sqlc.arg(thinking_tokens)::bigint, 0),
	COALESCE(NULLIF(btrim(sqlc.arg(telemetry_status)::text), ''), 'unknown'),
	COALESCE(NULLIF(sqlc.arg(ledger)::jsonb, 'null'::jsonb), '{}'::jsonb)
)
ON CONFLICT (dispatch_id) WHERE dispatch_id > 0 DO UPDATE SET
	run_id = CASE WHEN EXCLUDED.run_id > 0 THEN EXCLUDED.run_id ELSE run_telemetry.run_id END,
	task_id = CASE WHEN EXCLUDED.task_id <> '' THEN EXCLUDED.task_id ELSE run_telemetry.task_id END,
	part = CASE WHEN EXCLUDED.part <> '' THEN EXCLUDED.part ELSE run_telemetry.part END,
	model = CASE WHEN EXCLUDED.model <> '' THEN EXCLUDED.model ELSE run_telemetry.model END,
	tokens_in = GREATEST(CASE WHEN NOT sqlc.arg(replace_checkpoint)::boolean THEN run_telemetry.tokens_in END, EXCLUDED.tokens_in),
	tokens_out = GREATEST(CASE WHEN NOT sqlc.arg(replace_checkpoint) THEN run_telemetry.tokens_out END, EXCLUDED.tokens_out),
	cached_tokens = GREATEST(CASE WHEN NOT sqlc.arg(replace_checkpoint) THEN run_telemetry.cached_tokens END, EXCLUDED.cached_tokens),
	cache_creation_tokens = GREATEST(CASE WHEN NOT sqlc.arg(replace_checkpoint) THEN run_telemetry.cache_creation_tokens END, EXCLUDED.cache_creation_tokens),
	thinking_tokens = GREATEST(CASE WHEN NOT sqlc.arg(replace_checkpoint) THEN run_telemetry.thinking_tokens END, EXCLUDED.thinking_tokens),
	duration_ms = GREATEST(run_telemetry.duration_ms, EXCLUDED.duration_ms),
	cost_usd = GREATEST(CASE WHEN NOT sqlc.arg(replace_checkpoint) THEN run_telemetry.cost_usd END, EXCLUDED.cost_usd),
	runner_profile = CASE WHEN EXCLUDED.runner_profile <> '' THEN EXCLUDED.runner_profile ELSE run_telemetry.runner_profile END,
	skill_sha = CASE WHEN EXCLUDED.skill_sha <> '' THEN EXCLUDED.skill_sha ELSE run_telemetry.skill_sha END,
	status = CASE WHEN sqlc.arg(replace_checkpoint) OR EXCLUDED.status <> '' THEN EXCLUDED.status ELSE run_telemetry.status END,
	actor_kind = CASE WHEN sqlc.arg(replace_checkpoint) THEN run_telemetry.actor_kind ELSE EXCLUDED.actor_kind END,
	telemetry_status = CASE
		WHEN run_telemetry.telemetry_status IN ('complete', 'partial') AND EXCLUDED.telemetry_status IN ('interrupted', 'pre_launch_failed', 'unknown') THEN run_telemetry.telemetry_status
		WHEN EXCLUDED.telemetry_status <> 'unknown' THEN EXCLUDED.telemetry_status
		ELSE run_telemetry.telemetry_status
	END,
	ledger = CASE WHEN EXCLUDED.ledger <> '{}'::jsonb THEN EXCLUDED.ledger ELSE run_telemetry.ledger END
WHERE NOT sqlc.arg(replace_checkpoint) OR (run_telemetry.status = 'running' AND run_telemetry.telemetry_status = 'partial')
RETURNING id, created_at;

-- name: MetricsInsertHarnessEvent :one
INSERT INTO harness_event (
	occurred_at, project_key, task_key, part_key, run_id, dispatch_id,
	runner_profile, skill_sha, kind, code, target, duration_ms, bytes,
	is_first_error, meta
) VALUES (
	$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::jsonb
) RETURNING id, occurred_at;

-- name: MetricsFirstPassYieldWindow :one
WITH window_first AS (
	SELECT DISTINCT ON (r.task_id, r.plan_rev, r.part)
		r.id, r.task_id, r.plan_rev, r.part, d.verdict
	FROM decision d
	JOIN review_request r ON r.id = d.request_id
	WHERE d.decided_at >= sqlc.arg(since)::timestamptz
	  AND r.part IS NOT NULL
	ORDER BY r.task_id, r.plan_rev, r.part, r.id ASC
)
SELECT
	COUNT(*)::bigint AS total_parts_decided,
	COALESCE(SUM(CASE WHEN wf.verdict = 'approve' THEN 1 ELSE 0 END), 0)::bigint AS first_pass_approved,
	COALESCE(SUM(CASE WHEN wf.verdict = 'return' THEN 1 ELSE 0 END), 0)::bigint AS returned_first_pass
FROM window_first wf
WHERE NOT EXISTS (
	SELECT 1
	FROM review_request prev_r
	JOIN decision prev_d ON prev_d.request_id = prev_r.id
	WHERE prev_r.task_id = wf.task_id
	  AND prev_r.plan_rev = wf.plan_rev
	  AND prev_r.part = wf.part
	  AND prev_r.id < wf.id
);

-- name: MetricsDispatchSummaryWindow :one
SELECT
	COUNT(*)::bigint AS total,
	COALESCE(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END), 0)::bigint AS completed,
	COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0)::bigint AS failed,
	COALESCE(SUM(CASE WHEN status = 'stopped' THEN 1 ELSE 0 END), 0)::bigint AS stopped,
	COALESCE(SUM(CASE WHEN status IN ('pending_confirm', 'queued', 'running', 'stalled') THEN 1 ELSE 0 END), 0)::bigint AS active
FROM coordinator_dispatch
WHERE created_at >= sqlc.arg(since)::timestamptz;

-- name: MetricsCycleTimeQueueWindow :one
SELECT
	COUNT(*)::bigint AS samples,
	COALESCE(ROUND(AVG(EXTRACT(EPOCH FROM (started_at - created_at)) * 1000.0)), 0)::bigint AS avg_ms,
	COALESCE(ROUND(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (started_at - created_at)) * 1000.0)), 0)::bigint AS p50_ms,
	COALESCE(ROUND(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (started_at - created_at)) * 1000.0)), 0)::bigint AS p95_ms
FROM coordinator_dispatch
WHERE created_at >= sqlc.arg(since)::timestamptz
	AND started_at IS NOT NULL AND started_at >= created_at;

-- name: MetricsCycleTimeAgentWindow :one
WITH durations AS (
	SELECT EXTRACT(EPOCH FROM (ended_at - started_at)) * 1000.0 AS dur_ms
	FROM coordinator_dispatch
	WHERE created_at >= sqlc.arg(since)::timestamptz
		AND started_at IS NOT NULL AND ended_at IS NOT NULL
		AND ended_at >= started_at
	UNION ALL
	SELECT EXTRACT(EPOCH FROM (wr.ended_at - wr.started_at)) * 1000.0 AS dur_ms
	FROM work_run wr
	WHERE wr.started_at >= sqlc.arg(since)::timestamptz
		AND wr.ended_at IS NOT NULL AND wr.ended_at >= wr.started_at
		AND NOT EXISTS (
			SELECT 1 FROM coordinator_dispatch cd WHERE cd.work_run_id = wr.id
		)
)
SELECT
	COUNT(*)::bigint AS samples,
	COALESCE(ROUND(AVG(dur_ms)), 0)::bigint AS avg_ms,
	COALESCE(ROUND(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY dur_ms)), 0)::bigint AS p50_ms,
	COALESCE(ROUND(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY dur_ms)), 0)::bigint AS p95_ms
FROM durations;

-- name: MetricsCycleTimeEvalWindow :one
SELECT
	COUNT(*)::bigint AS samples,
	COALESCE(ROUND(AVG(duration_ms::double precision)), 0)::bigint AS avg_ms,
	COALESCE(ROUND(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY duration_ms::double precision)), 0)::bigint AS p50_ms,
	COALESCE(ROUND(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY duration_ms::double precision)), 0)::bigint AS p95_ms
FROM run_check_outcome
WHERE observed_at >= sqlc.arg(since)::timestamptz;

-- name: MetricsCycleTimeHumanWindow :one
SELECT
	COUNT(*)::bigint AS samples,
	COALESCE(ROUND(AVG(EXTRACT(EPOCH FROM (d.decided_at - r.requested_at)) * 1000.0)), 0)::bigint AS avg_ms,
	COALESCE(ROUND(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (d.decided_at - r.requested_at)) * 1000.0)), 0)::bigint AS p50_ms,
	COALESCE(ROUND(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (d.decided_at - r.requested_at)) * 1000.0)), 0)::bigint AS p95_ms
FROM review_request r
JOIN decision d ON d.request_id = r.id
WHERE r.part IS NOT NULL AND d.decided_at >= sqlc.arg(since)::timestamptz
	AND d.decided_at >= r.requested_at;

-- name: MetricsTelemetryByProfileWindow :many
WITH scoped AS (
	SELECT
		COALESCE(NULLIF(btrim(runner_profile), ''), NULLIF(btrim(model), ''), 'unknown')::text AS runner_profile,
		tokens_in,
		tokens_out,
		cached_tokens,
		thinking_tokens,
		cost_usd,
		duration_ms,
		CASE WHEN jsonb_typeof(ledger) = 'object' THEN ledger ELSE '{}'::jsonb END AS ledger
	FROM run_telemetry
	WHERE created_at >= sqlc.arg(since)::timestamptz
), parsed AS (
	SELECT
		runner_profile,
		tokens_in,
		tokens_out,
		cached_tokens,
		thinking_tokens,
		cost_usd,
		duration_ms,
		CASE WHEN (ledger->>'blind_edits') ~ '^[0-9]{1,18}$' THEN (ledger->>'blind_edits')::bigint ELSE 0 END AS blind_edits,
		CASE WHEN (ledger->>'denied_actions') ~ '^[0-9]{1,18}$' THEN (ledger->>'denied_actions')::bigint ELSE 0 END AS denied_actions,
		CASE WHEN (ledger->>'test_runs') ~ '^[0-9]{1,18}$' THEN (ledger->>'test_runs')::bigint ELSE 0 END AS test_runs,
		CASE WHEN (ledger->>'edit_fail_loops') ~ '^[0-9]{1,18}$' THEN (ledger->>'edit_fail_loops')::bigint ELSE 0 END AS edit_fail_loops,
		CASE WHEN (ledger->>'write_ops') ~ '^[0-9]{1,18}$' THEN (ledger->>'write_ops')::bigint ELSE 0 END AS write_ops,
		CASE WHEN (ledger->>'edits_after_last_test') ~ '^[0-9]{1,18}$' THEN (ledger->>'edits_after_last_test')::bigint ELSE 0 END AS edits_after_last_test,
		CASE WHEN (ledger->>'auto_compactions') ~ '^[0-9]{1,18}$' THEN (ledger->>'auto_compactions')::bigint ELSE 0 END AS auto_compactions,
		CASE WHEN (ledger->>'rot_aborts') ~ '^[0-9]{1,18}$' THEN (ledger->>'rot_aborts')::bigint ELSE 0 END AS rot_aborts,
		((ledger->>'rot_aborted') = 'true' OR (jsonb_typeof(ledger->'rot') = 'object' AND (ledger->'rot'->>'level') = 'abort')) AS rot_aborted
	FROM scoped
)
SELECT
	runner_profile,
	COUNT(*)::bigint AS telemetry_runs,
	COALESCE(SUM(CASE WHEN tokens_in > 0 OR tokens_out > 0 OR cached_tokens > 0 OR thinking_tokens > 0 OR cost_usd > 0 THEN 1 ELSE 0 END), 0)::bigint AS telemetry_with_tokens,
	COALESCE(SUM(tokens_in), 0)::bigint AS tokens_in,
	COALESCE(SUM(tokens_out), 0)::bigint AS tokens_out,
	COALESCE(SUM(cached_tokens), 0)::bigint AS cached_tokens,
	COALESCE(SUM(thinking_tokens), 0)::bigint AS thinking_tokens,
	COALESCE(SUM(cost_usd), 0)::double precision AS cost_usd,
	COALESCE(ROUND(AVG(duration_ms::double precision)), 0)::bigint AS avg_duration_ms,
	COALESCE(SUM(blind_edits), 0)::bigint AS blind_edits,
	COALESCE(SUM(denied_actions), 0)::bigint AS denied_actions,
	COALESCE(SUM(test_runs), 0)::bigint AS test_runs,
	COALESCE(SUM(edit_fail_loops), 0)::bigint AS edit_fail_loops,
	COALESCE(SUM(CASE WHEN write_ops > 0 AND (test_runs = 0 OR edits_after_last_test > 0) THEN 1 ELSE 0 END), 0)::bigint AS untested_runs,
	COALESCE(SUM(auto_compactions), 0)::bigint AS auto_compactions,
	COALESCE(SUM(CASE WHEN rot_aborts > 0 THEN rot_aborts WHEN rot_aborted THEN 1 ELSE 0 END), 0)::bigint AS rot_aborts
FROM parsed
GROUP BY 1
ORDER BY cost_usd DESC, telemetry_runs DESC, runner_profile ASC;

-- name: MetricsDispatchesByProfileWindow :many
SELECT
	COALESCE(NULLIF(btrim(profile_id), ''), 'unknown')::text AS runner_profile,
	COUNT(*)::bigint AS total,
	COALESCE(SUM(CASE WHEN started_at IS NOT NULL THEN 1 ELSE 0 END), 0)::bigint AS started,
	COALESCE(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END), 0)::bigint AS completed,
	COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0)::bigint AS failed,
	COALESCE(SUM(CASE WHEN status = 'stopped' THEN 1 ELSE 0 END), 0)::bigint AS stopped,
	COALESCE(SUM(CASE WHEN status = 'skipped' THEN 1 ELSE 0 END), 0)::bigint AS skipped,
	COALESCE(SUM(CASE WHEN status IN ('pending_confirm', 'queued', 'running', 'stalled') THEN 1 ELSE 0 END), 0)::bigint AS active,
	COALESCE(SUM(CASE WHEN interrupted_by_restart THEN 1 ELSE 0 END), 0)::bigint AS interrupted_by_restart
FROM coordinator_dispatch
WHERE created_at >= sqlc.arg(since)::timestamptz
GROUP BY 1
ORDER BY total DESC, runner_profile ASC;

-- name: MetricsTopFrictionWindow :many
SELECT
	kind, code, target,
	COUNT(*)::bigint AS events,
	COALESCE(SUM(CASE WHEN is_first_error THEN 1 ELSE 0 END), 0)::bigint AS first_error_events,
	COALESCE(ROUND(AVG(duration_ms::double precision)), 0)::bigint AS avg_duration_ms,
	COALESCE(SUM(bytes), 0)::bigint AS total_bytes
FROM harness_event
WHERE occurred_at >= sqlc.arg(since)::timestamptz
GROUP BY kind, code, target
ORDER BY events DESC, first_error_events DESC, kind ASC, code ASC, target ASC LIMIT 5;

-- name: MetricsFrictionSummaryWindow :one
SELECT
	COUNT(*)::bigint AS total_events,
	COALESCE(SUM(CASE WHEN is_first_error THEN 1 ELSE 0 END), 0)::bigint AS first_error_events,
	COALESCE(SUM(bytes), 0)::bigint AS context_bytes_total
FROM harness_event
WHERE occurred_at >= sqlc.arg(since)::timestamptz;

-- name: MetricsTopPathContentionWindow :many
SELECT
	p.path::text AS path,
	COUNT(*)::bigint AS dispatches,
	COUNT(DISTINCT d.task_key)::bigint AS tasks,
	COALESCE(SUM(CASE WHEN d.status = 'failed' THEN 1 ELSE 0 END), 0)::bigint AS failed_dispatches
FROM coordinator_dispatch d
CROSS JOIN LATERAL jsonb_array_elements_text(
	CASE WHEN jsonb_typeof(d.paths) = 'array' THEN d.paths ELSE '[]'::jsonb END
) AS p(path)
WHERE d.created_at >= sqlc.arg(since)::timestamptz AND btrim(p.path) <> ''
GROUP BY p.path
ORDER BY dispatches DESC, tasks DESC, p.path ASC LIMIT 5;

-- name: MetricsSkillVersionDispatchesWindow :many
SELECT
	COALESCE(NULLIF(btrim(skill_sha), ''), 'unknown')::text AS skill_sha,
	COUNT(*)::bigint AS dispatches,
	COALESCE(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END), 0)::bigint AS completed,
	COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0)::bigint AS failed,
	MAX(created_at)::timestamptz AS last_seen_at
FROM coordinator_dispatch
WHERE created_at >= sqlc.arg(since)::timestamptz
GROUP BY 1
ORDER BY last_seen_at DESC, skill_sha ASC;

-- name: MetricsSkillVersionTelemetryWindow :many
SELECT
	COALESCE(NULLIF(btrim(skill_sha), ''), 'unknown')::text AS skill_sha,
	COUNT(*)::bigint AS runs,
	COALESCE(SUM(tokens_in), 0)::bigint AS tokens_in,
	COALESCE(SUM(tokens_out), 0)::bigint AS tokens_out,
	COALESCE(SUM(cached_tokens), 0)::bigint AS cached_tokens,
	COALESCE(SUM(cost_usd), 0)::double precision AS cost_usd,
	COALESCE(ROUND(AVG(duration_ms::double precision)), 0)::bigint AS avg_duration_ms,
	MAX(created_at)::timestamptz AS last_seen_at
FROM run_telemetry
WHERE created_at >= sqlc.arg(since)::timestamptz
GROUP BY 1
ORDER BY last_seen_at DESC, skill_sha ASC;

-- name: MetricsSkillVersionFrictionWindow :many
SELECT
	COALESCE(NULLIF(btrim(skill_sha), ''), 'unknown')::text AS skill_sha,
	COUNT(*)::bigint AS friction_events,
	COALESCE(SUM(CASE WHEN is_first_error THEN 1 ELSE 0 END), 0)::bigint AS first_error_events,
	MAX(occurred_at)::timestamptz AS last_seen_at
FROM harness_event
WHERE occurred_at >= sqlc.arg(since)::timestamptz
GROUP BY 1
ORDER BY last_seen_at DESC, skill_sha ASC;

-- name: MetricsPromDispatchesTotal :many
SELECT
	COALESCE(NULLIF(btrim(profile_id), ''), 'unknown')::text AS runner_profile,
	status,
	COUNT(*)::bigint AS total
FROM coordinator_dispatch
GROUP BY 1, 2
ORDER BY 1 ASC, 2 ASC;

-- name: MetricsPromDispatchesActive :many
SELECT status, COUNT(*)::bigint AS active
FROM coordinator_dispatch
WHERE status IN ('pending_confirm', 'queued', 'running', 'stalled')
GROUP BY status
ORDER BY status ASC;

-- name: MetricsPromTokensTotal :many
SELECT
	COALESCE(NULLIF(btrim(runner_profile), ''), NULLIF(btrim(model), ''), 'unknown')::text AS runner_profile,
	COALESCE(SUM(tokens_in), 0)::bigint AS tokens_in,
	COALESCE(SUM(tokens_out), 0)::bigint AS tokens_out,
	COALESCE(SUM(cached_tokens), 0)::bigint AS cached_tokens,
	COALESCE(SUM(cost_usd), 0)::double precision AS cost_usd
FROM run_telemetry
GROUP BY 1
ORDER BY 1 ASC;

-- name: MetricsPromFrictionTotal :many
SELECT
	kind,
	COALESCE(NULLIF(btrim(code), ''), 'none')::text AS code,
	COUNT(*)::bigint AS total,
	COALESCE(SUM(CASE WHEN is_first_error THEN 1 ELSE 0 END), 0)::bigint AS first_errors
FROM harness_event
GROUP BY 1, 2
ORDER BY total DESC, kind ASC, code ASC;

-- name: MetricsListRunTelemetryWindow :many
SELECT
	id, run_id, task_id, part, model, tokens_in, tokens_out, cached_tokens, cache_creation_tokens,
	thinking_tokens, duration_ms, cost_usd, dispatch_id, runner_profile, skill_sha, status,
	actor_kind, telemetry_status, ledger, created_at
FROM run_telemetry
WHERE created_at >= sqlc.arg(since)::timestamptz
ORDER BY created_at ASC, id ASC LIMIT sqlc.arg(row_limit)::integer;

-- name: MetricsListHarnessEventsWindow :many
SELECT
	id, occurred_at, project_key, task_key, part_key, run_id, dispatch_id,
	runner_profile, skill_sha, kind, code, target, duration_ms, bytes, is_first_error, meta
FROM harness_event
WHERE occurred_at >= sqlc.arg(since)::timestamptz
ORDER BY occurred_at ASC, id ASC LIMIT sqlc.arg(row_limit)::integer;
