-- name: WorkspaceRuns :many
SELECT DISTINCT ON (u.part) u.id, u.part, u.root, u.branch, i.repo,
       i.branch AS target, (u.ended_at IS NULL)::boolean AS active,
       (u.tainted AND (u.taint_endorsed_at IS NULL OR coalesce(u.taint_endorsed_by, '') = ''
          OR u.taint_endorsed_at < u.tainted_at))::boolean AS blocked
FROM work_run u
JOIN item i ON i.task_id = u.task_id
JOIN current_plan p ON p.task_id = u.task_id AND p.plan_rev = u.plan_rev
WHERE i.number = $1 AND (u.ended_at IS NULL OR u.request_id IS NOT NULL)
ORDER BY u.part, u.id DESC;
