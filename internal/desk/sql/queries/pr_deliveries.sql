-- Queries for internal/desk/pr_publish.go (L4 PR delivery tracking)

-- name: PRDeliveryGetByBranches :one
SELECT id, repo, task_key, source_branch, target_branch, provider,
       remote_url, create_pr_url, title, description, head_sha,
       status, published_at, merged_at, updated_at
FROM pr_deliveries
WHERE repo = $1
  AND source_branch = $2
  AND target_branch = $3;

-- name: PRDeliveryUpsertPublished :one
INSERT INTO pr_deliveries (
    repo, task_key, source_branch, target_branch, provider,
    remote_url, create_pr_url, title, description, head_sha,
    status, published_at, merged_at, updated_at
) VALUES (
    sqlc.arg(repo)::text,
    sqlc.arg(task_key)::text,
    sqlc.arg(source_branch)::text,
    sqlc.arg(target_branch)::text,
    sqlc.arg(provider)::text,
    sqlc.arg(remote_url)::text,
    sqlc.arg(create_pr_url)::text,
    sqlc.arg(title)::text,
    sqlc.arg(description)::text,
    sqlc.arg(head_sha)::text,
    'published',
    clock_timestamp(),
    NULL,
    clock_timestamp()
)
ON CONFLICT (repo, source_branch, target_branch) DO UPDATE SET
    task_key = CASE WHEN EXCLUDED.task_key <> '' THEN EXCLUDED.task_key ELSE pr_deliveries.task_key END,
    provider = EXCLUDED.provider,
    remote_url = EXCLUDED.remote_url,
    create_pr_url = EXCLUDED.create_pr_url,
    title = EXCLUDED.title,
    description = EXCLUDED.description,
    head_sha = EXCLUDED.head_sha,
    status = 'published',
    published_at = clock_timestamp(),
    merged_at = NULL,
    updated_at = clock_timestamp()
RETURNING id, repo, task_key, source_branch, target_branch, provider,
          remote_url, create_pr_url, title, description, head_sha,
          status, published_at, merged_at, updated_at;

-- name: PRDeliveryMarkMerged :one
UPDATE pr_deliveries
SET status = 'merged',
    merged_at = COALESCE(merged_at, clock_timestamp()),
    updated_at = clock_timestamp()
WHERE repo = $1
  AND source_branch = $2
  AND target_branch = $3
RETURNING id, repo, task_key, source_branch, target_branch, provider,
          remote_url, create_pr_url, title, description, head_sha,
          status, published_at, merged_at, updated_at;

-- name: PRDeliveryListTaskChecks :many
SELECT DISTINCT ON (e.scenario)
       e.scenario::text AS name,
       (e.status = 'passed')::boolean AS passed
FROM review_scenario_evidence e
JOIN review_request r ON r.id = e.request_id
JOIN item i ON i.task_id = r.task_id
WHERE i.number = CASE WHEN upper(btrim(sqlc.arg(task_key)::text)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$' AND pg_input_is_valid(split_part(upper(btrim(sqlc.arg(task_key)::text)), '-', 2), 'integer') THEN split_part(upper(btrim(sqlc.arg(task_key)::text)), '-', 2)::int END
ORDER BY e.scenario, e.id DESC;

-- name: PRDeliveryListRunChecks :many
SELECT DISTINCT ON (o.check_key)
       o.check_key::text AS name,
       o.passed::boolean AS passed
FROM run_check_outcome o
JOIN item i ON i.task_id = o.task_id
WHERE i.number = CASE WHEN upper(btrim(sqlc.arg(task_key)::text)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$' AND pg_input_is_valid(split_part(upper(btrim(sqlc.arg(task_key)::text)), '-', 2), 'integer') THEN split_part(upper(btrim(sqlc.arg(task_key)::text)), '-', 2)::int END
ORDER BY o.check_key, o.id DESC;

-- name: PRDeliveryTaskUpsert :exec
INSERT INTO pr_delivery_tasks (
    delivery_id, task_key, source_branch, reviewed_sha
) VALUES (
    sqlc.arg(delivery_id)::bigint,
    sqlc.arg(task_key)::text,
    sqlc.arg(source_branch)::text,
    sqlc.arg(reviewed_sha)::text
)
ON CONFLICT (delivery_id, task_key) DO UPDATE SET
    source_branch = CASE WHEN EXCLUDED.source_branch <> '' THEN EXCLUDED.source_branch ELSE pr_delivery_tasks.source_branch END,
    reviewed_sha = CASE WHEN EXCLUDED.reviewed_sha <> '' THEN EXCLUDED.reviewed_sha ELSE pr_delivery_tasks.reviewed_sha END;

-- name: PRDeliveryTasksListByDelivery :many
SELECT dt.task_key::text AS task_key,
       COALESCE(t.title, '')::text AS title,
       dt.source_branch::text AS source_branch,
       dt.reviewed_sha::text AS reviewed_sha
FROM pr_delivery_tasks dt
LEFT JOIN item i ON i.number = CASE WHEN upper(btrim(dt.task_key)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$' AND pg_input_is_valid(split_part(upper(btrim(dt.task_key)), '-', 2), 'integer') THEN split_part(upper(btrim(dt.task_key)), '-', 2)::int END
LEFT JOIN task t ON t.id = i.task_id
WHERE dt.delivery_id = sqlc.arg(delivery_id)::bigint
ORDER BY COALESCE(i.number, 0) ASC, dt.task_key ASC;

-- name: PRDeliveryGetTaskMeta :one
SELECT (split_part(upper(btrim(sqlc.arg(task_key)::text)), '-', 1) || '-' || i.number)::text AS task_key,
       t.title::text AS title,
       COALESCE(NULLIF(wr.branch, ''), NULLIF(gp.branch, ''), NULLIF(i.branch, ''), '')::text AS source_branch,
       COALESCE(NULLIF(gp.reviewed_commit, ''), NULLIF(rr.commits ->> sqlc.arg(repo)::text, ''), '')::text AS reviewed_sha
FROM item i
JOIN task t ON t.id = i.task_id
LEFT JOIN LATERAL (
    SELECT r.id, r.commits
    FROM review_request r
    WHERE r.task_id = i.task_id AND r.part IS NOT NULL
    ORDER BY r.id DESC
    LIMIT 1
) rr ON true
LEFT JOIN LATERAL (
    SELECT g.branch, g.reviewed_commit
    FROM git_proof g
    WHERE g.request_id = rr.id AND g.repo = sqlc.arg(repo)::text
    ORDER BY g.observed_at DESC
    LIMIT 1
) gp ON true
LEFT JOIN work_run wr ON wr.request_id = rr.id
WHERE i.number = CASE WHEN upper(btrim(sqlc.arg(task_key)::text)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$' AND pg_input_is_valid(split_part(upper(btrim(sqlc.arg(task_key)::text)), '-', 2), 'integer') THEN split_part(upper(btrim(sqlc.arg(task_key)::text)), '-', 2)::int END;

-- name: PRDeliveryDiscoverBranchTasks :many
SELECT DISTINCT ON (i.number)
       COALESCE(NULLIF(existing_dt.task_key, ''), (COALESCE(NULLIF(repo_prefix.prefix, ''), 'VRN') || '-' || i.number))::text AS task_key,
       t.title::text AS title,
       COALESCE(NULLIF(wr.branch, ''), NULLIF(gp.branch, ''), NULLIF(i.branch, ''), sqlc.arg(source_branch)::text)::text AS source_branch,
       COALESCE(NULLIF(gp.reviewed_commit, ''), NULLIF(rr.commits ->> sqlc.arg(repo)::text, ''), '')::text AS reviewed_sha
FROM item i
JOIN task t ON t.id = i.task_id
JOIN review_request rr ON rr.task_id = i.task_id AND rr.part IS NOT NULL
LEFT JOIN decision d ON d.request_id = rr.id
LEFT JOIN git_proof gp ON gp.request_id = rr.id AND gp.repo = sqlc.arg(repo)::text
LEFT JOIN work_run wr ON wr.request_id = rr.id
LEFT JOIN LATERAL (
    SELECT upper(btrim(dt.task_key)) AS task_key
    FROM pr_delivery_tasks dt JOIN pr_deliveries pd ON pd.id = dt.delivery_id
    WHERE pd.repo = sqlc.arg(repo)::text AND i.number = CASE WHEN upper(btrim(dt.task_key)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$' AND pg_input_is_valid(split_part(upper(btrim(dt.task_key)), '-', 2), 'integer') THEN split_part(upper(btrim(dt.task_key)), '-', 2)::int END
    ORDER BY pd.updated_at DESC, pd.id DESC LIMIT 1
) existing_dt ON true
LEFT JOIN LATERAL (
    SELECT split_part(upper(btrim(k.task_key)), '-', 1) AS prefix
    FROM (
        SELECT pd.task_key, pd.updated_at, pd.id FROM pr_deliveries pd WHERE pd.repo = sqlc.arg(repo)::text AND pd.task_key <> ''
        UNION ALL
        SELECT dt.task_key, pd.updated_at, pd.id FROM pr_delivery_tasks dt JOIN pr_deliveries pd ON pd.id = dt.delivery_id WHERE pd.repo = sqlc.arg(repo)::text
    ) k
    WHERE upper(btrim(k.task_key)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$'
    ORDER BY k.updated_at DESC, k.id DESC LIMIT 1
) repo_prefix ON true
WHERE t.kind = 'work'
  AND COALESCE(d.verdict, 'approve') = 'approve'
  AND (
      (gp.repo = sqlc.arg(repo)::text AND gp.branch = sqlc.arg(source_branch)::text)
      OR (
          cardinality(sqlc.arg(commit_shas)::text[]) > 0
          AND (
              gp.reviewed_commit = ANY(sqlc.arg(commit_shas)::text[])
              OR gp.observed_head = ANY(sqlc.arg(commit_shas)::text[])
              OR (rr.commits ->> sqlc.arg(repo)::text) = ANY(sqlc.arg(commit_shas)::text[])
          )
      )
      OR (
          i.repo = sqlc.arg(repo)::text
          AND i.branch = sqlc.arg(source_branch)::text
          AND d.verdict = 'approve'
      )
  )
ORDER BY i.number ASC, gp.observed_at DESC NULLS LAST, rr.id DESC;

-- name: PRDeliveryListMultiTaskChecks :many
WITH latest AS (
    SELECT DISTINCT ON (i.task_id, e.scenario)
           e.scenario::text AS name,
           (e.status = 'passed')::boolean AS passed
    FROM review_scenario_evidence e
    JOIN review_request r ON r.id = e.request_id
    JOIN item i ON i.task_id = r.task_id
    WHERE i.number = ANY(ARRAY(
        SELECT CASE WHEN upper(btrim(tk.raw)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$' AND pg_input_is_valid(split_part(upper(btrim(tk.raw)), '-', 2), 'integer') THEN split_part(upper(btrim(tk.raw)), '-', 2)::int END
        FROM unnest(sqlc.arg(task_keys)::text[]) AS tk(raw)
    ))
    ORDER BY i.task_id, e.scenario, e.id DESC
)
SELECT name::text AS name,
       bool_and(passed)::boolean AS passed
FROM latest
GROUP BY name
ORDER BY name ASC;

-- name: PRDeliveryListMultiRunChecks :many
WITH latest AS (
    SELECT DISTINCT ON (i.task_id, o.check_key)
           o.check_key::text AS name,
           o.passed::boolean AS passed
    FROM run_check_outcome o
    JOIN item i ON i.task_id = o.task_id
    WHERE i.number = ANY(ARRAY(
        SELECT CASE WHEN upper(btrim(tk.raw)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*$' AND pg_input_is_valid(split_part(upper(btrim(tk.raw)), '-', 2), 'integer') THEN split_part(upper(btrim(tk.raw)), '-', 2)::int END
        FROM unnest(sqlc.arg(task_keys)::text[]) AS tk(raw)
    ))
    ORDER BY i.task_id, o.check_key, o.id DESC
)
SELECT name::text AS name,
       bool_and(passed)::boolean AS passed
FROM latest
GROUP BY name
ORDER BY name ASC;
