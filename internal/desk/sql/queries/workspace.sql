-- name: WorkspaceRuns :many
SELECT DISTINCT ON (u.part) u.id, u.part, u.root, u.branch, i.repo,
       COALESCE(NULLIF(pp.target_branches ->> i.repo, ''), i.branch)::text AS target,
       (u.ended_at IS NULL)::boolean AS active,
       (u.tainted AND (u.taint_endorsed_at IS NULL OR coalesce(u.taint_endorsed_by, '') = ''
          OR u.taint_endorsed_at < u.tainted_at))::boolean AS blocked
FROM work_run u
JOIN item i ON i.task_id = u.task_id
JOIN current_plan p ON p.task_id = u.task_id AND p.plan_rev = u.plan_rev
JOIN plan_part pp ON pp.task_id = u.task_id AND pp.plan_rev = u.plan_rev AND pp.part = u.part
WHERE i.number = $1 AND (u.ended_at IS NULL OR u.request_id IS NOT NULL)
ORDER BY u.part, u.id DESC;
