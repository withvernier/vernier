-- name: DayListCriticalPriorities :many
SELECT g.letter_id, COALESCE(i.number, 0)::integer AS number, g.part, cr.change_text
FROM critical_gate g
JOIN critical_request cr ON cr.letter_id = g.letter_id
JOIN item i ON i.task_id = g.task_id
JOIN task t ON t.id = g.task_id
WHERE g.status = 'pending'
  AND t.closed_status IS NULL
ORDER BY g.letter_id ASC;

-- name: DayListReviewPriorities :many
SELECT r.id,
       CASE WHEN r.part IS NULL THEN 'plan' ELSE 'result' END::text AS kind,
       COALESCE(r.part, '')::text AS part,
       COALESCE(i.number, 0)::integer AS number,
       t.title
FROM inbox r
JOIN item i ON i.task_id = r.task_id
JOIN task t ON t.id = r.task_id
WHERE t.closed_status IS NULL
ORDER BY r.id ASC;

-- name: DayListQuestionPriorities :many
SELECT q.letter_id, COALESCE(i.number, 0)::integer AS number, l.title
FROM question q
JOIN letter l ON l.id = q.letter_id
JOIN message_task mt ON mt.message_id = q.letter_id
JOIN item i ON i.task_id = mt.task_id
JOIN task t ON t.id = mt.task_id
LEFT JOIN current_plan cp ON cp.task_id = mt.task_id
WHERE q.answer IS NULL
  AND t.closed_status IS NULL
  AND q.plan_rev = COALESCE(cp.plan_rev, 0)
  AND (NOT sqlc.arg(exclude_private)::boolean OR NOT l.private)
ORDER BY q.letter_id ASC;

-- name: DayListMergePriorities :many
SELECT COALESCE(i.number, 0)::integer AS number,
       t.title,
       COUNT(p.part)::integer AS parts_due
FROM work_progress w
JOIN task t ON t.id = w.task_id
JOIN item i ON i.task_id = t.id
JOIN part_progress p ON p.task_id = t.id AND cardinality(p.repos_due) > 0
WHERE w.state = 'merge_due'
  AND t.closed_status IS NULL
GROUP BY i.number, t.title
ORDER BY i.number ASC;

-- name: DayListActiveRuns :many
SELECT u.id, COALESCE(i.number, 0)::integer AS number, u.part, u.branch, u.holder,
       COALESCE(SUM(rt.tokens_in), 0)::bigint AS tokens_in,
       COALESCE(SUM(rt.tokens_out), 0)::bigint AS tokens_out,
       COALESCE(SUM(rt.duration_ms), 0)::bigint AS duration_ms,
       COALESCE(SUM(rt.cost_usd), 0)::double precision AS cost_usd
FROM work_run u
JOIN item i ON i.task_id = u.task_id
LEFT JOIN run_telemetry rt ON rt.run_id = u.id
WHERE u.ended_at IS NULL
GROUP BY u.id, i.number, u.part, u.branch, u.holder
ORDER BY u.id DESC;

-- name: DayGetTelemetryTotals :one
SELECT COUNT(*)::bigint AS records,
       COALESCE(SUM(tokens_in), 0)::bigint AS tokens_in,
       COALESCE(SUM(tokens_out), 0)::bigint AS tokens_out,
       COALESCE(SUM(duration_ms), 0)::bigint AS duration_ms,
       COALESCE(SUM(cost_usd), 0)::double precision AS cost_usd
FROM run_telemetry;

-- name: DayCountGitProofs :one
SELECT COUNT(*)
FROM git_proof;

-- name: DayListRecentMerges :many
SELECT COALESCE(i.number, 0)::integer AS number, gp.reviewed_commit, gp.branch, gp.observed_at
FROM git_proof gp
JOIN review_request r ON r.id = gp.request_id
JOIN item i ON i.task_id = r.task_id
ORDER BY gp.observed_at DESC
LIMIT 10;

-- name: DayGetZoneCounts :one
SELECT
    COALESCE(SUM(CASE WHEN zone = 'confirmed' THEN 1 ELSE 0 END), 0)::bigint AS confirmed,
    COALESCE(SUM(CASE WHEN zone = 'private' THEN 1 ELSE 0 END), 0)::bigint AS private,
    COALESCE(SUM(CASE WHEN zone = 'derived' THEN 1 ELSE 0 END), 0)::bigint AS derived
FROM context_zones;

-- name: DayCountVisibleBlobs :one
SELECT COUNT(DISTINCT b.sha256)
FROM desk_blobs b
WHERE (
    EXISTS(SELECT 1 FROM context_zones z WHERE z.blob_sha256 = b.sha256 AND z.zone IN ('confirmed', 'derived'))
    OR EXISTS(SELECT 1 FROM message_provenance mp WHERE mp.sanitized_blob_sha256 = b.sha256 AND mp.confidentiality = 'public' AND mp.integrity = 'trusted')
)
AND NOT EXISTS(SELECT 1 FROM context_zones z WHERE z.blob_sha256 = b.sha256 AND z.zone = 'private')
AND NOT EXISTS(SELECT 1 FROM message_provenance mp WHERE mp.sanitized_blob_sha256 = b.sha256 AND mp.confidentiality = 'private');

-- name: DayCountAllBlobs :one
SELECT COUNT(*)
FROM desk_blobs;

-- name: DayCountPendingOOBCommits :one
SELECT COUNT(*)
FROM git_oob_commit
WHERE status = 'pending';

-- name: DayListPendingOOBCommits :many
SELECT id, repo, branch, commit_sha, author, subject,
       files, affected_c4, affected_specs, affected_adrs,
       active_task_overlaps, reflexion_ok, letter_id, status, detected_at
FROM git_oob_commit
WHERE status = 'pending'
ORDER BY detected_at DESC, id DESC
LIMIT 20;

-- name: DayListLifecycleRequests :many
SELECT COALESCE(i.number, 0)::integer AS number,
       r.id,
       r.plan_rev,
       COALESCE(r.part, '')::text AS part,
       r.requested_at,
       r.commits,
       COALESCE(d.verdict, '')::text AS verdict,
       COALESCE(d.reason, '')::text AS reason,
       d.decided_at
FROM review_request r
JOIN item i ON i.task_id = r.task_id
LEFT JOIN decision d ON d.request_id = r.id
ORDER BY i.number ASC, r.id ASC;
