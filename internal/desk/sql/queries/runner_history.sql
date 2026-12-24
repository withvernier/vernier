-- name: MetricsRunnerHistory :many
WITH latest AS (
    SELECT DISTINCT ON (wr.id, CASE WHEN wr.id IS NULL THEN rt.id END)
        rt.id AS telemetry_id, wr.id AS work_run_id, rt.created_at, rt.duration_ms,
        rt.runner_profile, rt.skill_sha, rt.ledger,
        cd.trigger_event,
        COALESCE(wr.task_id, cd.task_id) AS task_id,
        COALESCE(wr.plan_rev, cd.plan_version) AS plan_rev,
        COALESCE(wr.part, cd.part_key) AS part,
        wr.request_id
    FROM run_telemetry rt
    LEFT JOIN coordinator_dispatch cd ON cd.id = rt.dispatch_id
    LEFT JOIN work_run wr ON wr.id = COALESCE(NULLIF(rt.run_id, 0), cd.work_run_id)
    LEFT JOIN item i ON i.task_id = COALESCE(wr.task_id, cd.task_id)
    WHERE rt.actor_kind = 'worker'
        AND rt.created_at >= sqlc.arg(since)::timestamptz
        AND rt.created_at <= sqlc.arg(as_of)::timestamptz
        AND COALESCE(NULLIF(i.repo, ''), cd.repo) = sqlc.arg(project)::text
        AND (cd.repo IS NULL OR cd.repo IN ('', sqlc.arg(project)::text))
        AND wr.tainted IS NOT TRUE
        AND (cd.work_run_id IS NULL OR cd.work_run_id = 0 OR rt.run_id = 0 OR cd.work_run_id = rt.run_id)
        AND (wr.id IS NULL OR cd.id IS NULL OR (
            (cd.task_id IS NULL OR cd.task_id = wr.task_id)
            AND cd.plan_version = wr.plan_rev AND cd.part_key = wr.part
        ))
    ORDER BY wr.id, CASE WHEN wr.id IS NULL THEN rt.id END, rt.created_at DESC, rt.id DESC
),
bounded AS (
    SELECT *
    FROM latest
    ORDER BY created_at DESC, telemetry_id DESC
    LIMIT LEAST(GREATEST(sqlc.arg(row_limit)::integer, 0), 5000)
)
SELECT b.telemetry_id, COALESCE(b.work_run_id, 0)::bigint AS work_run_id, b.created_at,
    b.runner_profile, b.skill_sha, b.duration_ms,
    COALESCE(t.title, '')::text AS task_title,
    COALESCE(b.trigger_event, '')::text AS trigger_event,
    s.paths::jsonb AS scope_paths,
    (CASE WHEN risk.profile->>'source' = 'measured' THEN risk.profile->'changed_lines' END)::jsonb AS diff_lines,
    (b.ledger->'recorded_turns')::jsonb AS recorded_turns,
    (b.ledger->'rot_aborts')::jsonb AS rot_aborts,
    CASE WHEN b.ledger->>'coverage' IS DISTINCT FROM 'none' THEN b.ledger->'edit_fail_loops' END::jsonb AS edit_fail_loops,
    CASE WHEN b.ledger->>'coverage' IS DISTINCT FROM 'none' THEN b.ledger->'tool_calls_total' END::jsonb AS tool_calls,
    CASE WHEN b.ledger->>'coverage' IS DISTINCT FROM 'none' THEN b.ledger->'tool_errors_total' END::jsonb AS tool_errors,
    COALESCE(d.verdict, '')::text AS verdict,
    d.decided_at,
    (d.request_id IS NOT NULL AND NOT EXISTS (
        SELECT 1
        FROM review_request earlier
        JOIN decision prior ON prior.request_id = earlier.id
        WHERE (earlier.task_id, earlier.plan_rev, earlier.part) = (r.task_id, r.plan_rev, r.part)
            AND earlier.id < r.id AND prior.decided_at <= sqlc.arg(as_of)::timestamptz
    ))::boolean AS first_decided
FROM bounded b
LEFT JOIN task t ON t.id = b.task_id
LEFT JOIN desk_scope s ON (s.task_id, s.plan_rev, s.part) = (b.task_id, b.plan_rev, b.part)
LEFT JOIN review_request r ON r.id = b.request_id
    AND (r.task_id, r.plan_rev, r.part) = (b.task_id, b.plan_rev, b.part)
LEFT JOIN decision d ON d.request_id = r.id AND d.decided_at <= sqlc.arg(as_of)::timestamptz
LEFT JOIN desk_result_risk risk ON risk.request_id = r.id
ORDER BY b.created_at DESC, b.telemetry_id DESC;
