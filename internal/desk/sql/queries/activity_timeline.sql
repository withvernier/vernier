-- Activity timeline report queries (GET /api/reports/activity-timeline)

-- name: ActivityListWorkRuns :many
SELECT u.id,
       COALESCE(i.number, 0)::integer AS task_number,
       COALESCE(t.title, '')::text AS task_title,
       u.part,
       u.holder,
       COALESCE(u.outcome, 'running')::text AS status,
       u.started_at,
       u.ended_at
FROM work_run u
JOIN item i ON i.task_id = u.task_id
JOIN task t ON t.id = u.task_id
WHERE u.started_at <= sqlc.arg(until_ts)::timestamptz
  AND (u.ended_at IS NULL OR u.ended_at >= sqlc.arg(since_ts)::timestamptz)
ORDER BY u.started_at ASC, u.id ASC;

-- name: ActivityListDispatches :many
SELECT d.id,
       d.task_key,
       d.task_title,
       d.part_key,
       COALESCE(NULLIF(btrim(d.holder), ''), d.profile_id, '')::text AS holder,
       d.status,
       d.work_run_id,
       d.started_at,
       d.ended_at,
       d.error_message
FROM coordinator_dispatch d
WHERE d.started_at IS NOT NULL
  AND d.started_at <= sqlc.arg(until_ts)::timestamptz
  AND (d.ended_at IS NULL OR d.ended_at >= sqlc.arg(since_ts)::timestamptz)
ORDER BY d.started_at ASC, d.id ASC;

-- name: ActivityListReturnedDecisions :many
SELECT d.request_id,
       COALESCE(i.number, 0)::integer AS task_number,
       COALESCE(r.part, '')::text AS part,
       COALESCE(d.reason, '')::text AS reason,
       d.decided_at
FROM decision d
JOIN review_request r ON r.id = d.request_id
JOIN item i ON i.task_id = r.task_id
WHERE d.verdict = 'return'
  AND d.decided_at >= sqlc.arg(since_ts)::timestamptz
  AND d.decided_at <= sqlc.arg(until_ts)::timestamptz
ORDER BY d.decided_at DESC, d.request_id DESC
LIMIT 50;

-- name: ActivityListFailedDispatches :many
SELECT d.id,
       d.task_key,
       d.part_key,
       d.status,
       d.error_message,
       COALESCE(d.ended_at, d.updated_at, d.created_at)::timestamptz AS event_at
FROM coordinator_dispatch d
WHERE d.status IN ('failed', 'stalled', 'stopped')
  AND COALESCE(d.ended_at, d.updated_at, d.created_at) >= sqlc.arg(since_ts)::timestamptz
  AND COALESCE(d.ended_at, d.updated_at, d.created_at) <= sqlc.arg(until_ts)::timestamptz
ORDER BY COALESCE(d.ended_at, d.updated_at, d.created_at) DESC, d.id DESC
LIMIT 50;

-- name: ActivityListTestGuardFailures :many
SELECT tg.id,
       COALESCE(i.number, 0)::integer AS task_number,
       tg.part,
       (tg.waived_by_letter IS NOT NULL)::boolean AS waived,
       tg.observed_at
FROM test_guard_outcome tg
JOIN item i ON i.task_id = tg.task_id
WHERE NOT tg.passed
  AND tg.observed_at >= sqlc.arg(since_ts)::timestamptz
  AND tg.observed_at <= sqlc.arg(until_ts)::timestamptz
ORDER BY tg.observed_at DESC, tg.id DESC
LIMIT 50;

-- name: ActivityListPendingReviews :many
SELECT r.id,
       COALESCE(i.number, 0)::integer AS task_number,
       COALESCE(r.part, '')::text AS part,
       rr.requested_at
FROM inbox r
JOIN review_request rr ON rr.id = r.id
JOIN item i ON i.task_id = r.task_id
ORDER BY rr.requested_at DESC, r.id DESC
LIMIT 50;

-- name: ActivityListOperatorDecisions :many
SELECT src.created_at::timestamptz AS created_at,
       src.decided_at::timestamptz AS decided_at,
       src.verdict::text AS verdict
FROM (
    SELECT r.requested_at AS created_at,
           d.decided_at AS decided_at,
           d.verdict AS verdict
    FROM decision d
    JOIN review_request r ON r.id = d.request_id
    WHERE d.decided_at >= sqlc.arg(since_ts)::timestamptz
      AND d.decided_at <= sqlc.arg(until_ts)::timestamptz
      AND d.actor_id NOT IN ('system:green_autopilot', 'coordinator:chief')
    UNION ALL
    SELECT c.created_at AS created_at,
           c.decided_at AS decided_at,
           c.status AS verdict
    FROM coordinator_action_card c
    WHERE c.decided_at IS NOT NULL
      AND c.decided_at >= sqlc.arg(since_ts)::timestamptz
      AND c.decided_at <= sqlc.arg(until_ts)::timestamptz
      AND c.status IN ('accepted', 'rejected', 'edited', 'overridden')
      AND c.decided_by NOT IN ('system:green_autopilot', 'coordinator:chief')
      AND NOT (
          c.kind = 'gate_decision'
          AND c.status = 'accepted'
          AND COALESCE(c.proposed_action->>'action', '') IN ('approve_plan', 'approve_submit')
      )
) src
ORDER BY src.decided_at ASC, src.created_at ASC;
