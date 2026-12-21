-- name: GitWatchListPendingCommits :many
SELECT DISTINCT COALESCE(due.sha, '')::text AS sha
FROM (
    SELECT p.request_id, p.commits ->> i.repo AS sha
    FROM part_progress p
    JOIN item i USING (task_id)
    JOIN work_progress w USING (task_id)
    WHERE i.repo = $1 AND i.branch = $2
      AND p.target_branches ->> i.repo = i.branch
      AND p.state = 'accepted'
      AND w.state = 'merge_due'
      AND i.repo = ANY(p.repos_due)
) due;

-- name: GitWatchInsertGitProofs :execrows
INSERT INTO git_proof (request_id, repo, branch, reviewed_commit, observed_head, evidence_ref)
SELECT due.request_id, $1, $2, due.sha, seen.head, 'git merge-base --is-ancestor'
FROM (
    SELECT p.request_id, p.commits ->> i.repo AS sha
    FROM part_progress p
    JOIN item i USING (task_id)
    JOIN work_progress w USING (task_id)
    WHERE i.repo = $1 AND i.branch = $2
      AND p.target_branches ->> i.repo = i.branch
      AND p.state = 'accepted'
      AND w.state = 'merge_due'
      AND i.repo = ANY(p.repos_due)
) due
JOIN (
    SELECT r.sha, h.head
    FROM unnest(sqlc.arg(reviewed)::text[]) WITH ORDINALITY AS r(sha, ord)
    JOIN unnest(sqlc.arg(heads)::text[]) WITH ORDINALITY AS h(head, ord) USING (ord)
) seen USING (sha)
ON CONFLICT DO NOTHING;

-- name: GitWatchGetMainCursor :one
SELECT last_seen_sha
FROM git_main_cursor
WHERE repo = $1 AND branch = $2;

-- name: GitWatchInsertMainCursor :exec
INSERT INTO git_main_cursor (repo, branch, last_seen_sha)
VALUES ($1, $2, $3)
ON CONFLICT (repo, branch) DO NOTHING;

-- name: GitWatchUpdateMainCursor :exec
UPDATE git_main_cursor
SET last_seen_sha = $3,
    updated_at = now()
WHERE repo = $1 AND branch = $2;

-- name: GitWatchUpsertMainCursor :exec
INSERT INTO git_main_cursor (repo, branch, last_seen_sha, updated_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (repo, branch) DO UPDATE
SET last_seen_sha = EXCLUDED.last_seen_sha,
    updated_at = now();

-- name: GitWatchListOOBFilterSHAs :many
SELECT 'merge_applied'::text AS kind, ma.applied_sha AS sha FROM (
    SELECT m1.applied_sha FROM harness_merge_log m1 WHERE m1.repo = $1 AND m1.branch = $2 ORDER BY m1.id DESC LIMIT 200
) ma
UNION ALL
SELECT 'merge_source'::text, ms.source_sha FROM (
    SELECT m2.source_sha FROM harness_merge_log m2 WHERE m2.repo = $1 AND m2.branch = $2 AND m2.source_sha <> '' ORDER BY m2.id DESC LIMIT 200
) ms
UNION ALL
SELECT 'proof'::text, gp1.reviewed_commit FROM git_proof gp1 WHERE gp1.repo = $1 AND gp1.branch = $2
UNION ALL
SELECT 'proof'::text, gp2.observed_head FROM git_proof gp2 WHERE gp2.repo = $1 AND gp2.branch = $2
UNION ALL
SELECT 'oob'::text, oc.commit_sha FROM git_oob_commit oc WHERE oc.repo = $1 AND oc.branch = $2;

-- name: MergeVerifyGitProofCount :one
SELECT (COUNT(DISTINCT request_id) = sqlc.arg(expected_count)::bigint) AS verified
FROM git_proof
WHERE repo = $1
  AND branch = $2
  AND request_id = ANY(sqlc.arg(request_ids)::bigint[]);

-- name: MergeListPendingRequestsByCommits :many
SELECT due.request_id, r.task_id
FROM (
    SELECT p.request_id, p.commits ->> i.repo AS sha
    FROM part_progress p
    JOIN item i USING (task_id)
    JOIN work_progress w USING (task_id)
    WHERE i.repo = $1 AND i.branch = $2
      AND p.target_branches ->> i.repo = i.branch
      AND p.state = 'accepted'
      AND w.state = 'merge_due'
      AND i.repo = ANY(p.repos_due)
) due
JOIN review_request r ON r.id = due.request_id
WHERE due.sha = ANY(sqlc.arg(commits)::text[])
ORDER BY due.request_id;

-- name: MergeInsertHarnessLog :exec
INSERT INTO harness_merge_log (
    repo, branch, applied_sha, source_sha, merge_kind, task_id, request_id
) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (repo, branch, applied_sha) DO UPDATE
SET source_sha = COALESCE(NULLIF(harness_merge_log.source_sha, ''), EXCLUDED.source_sha),
    task_id    = COALESCE(harness_merge_log.task_id, EXCLUDED.task_id),
    request_id = COALESCE(harness_merge_log.request_id, EXCLUDED.request_id);

-- name: BranchNoticeListWatched :many
SELECT DISTINCT u.task_id AS task, u.branch
FROM work_run u
JOIN item i USING (task_id)
JOIN current_plan p USING (task_id, plan_rev)
JOIN part_progress a USING (task_id, plan_rev, part)
WHERE i.repo = $1 AND i.branch = $2
  AND p.verdict = 'approve'
  AND (
      u.ended_at IS NULL
      OR (u.request_id = a.request_id AND a.state IN ('review', 'accepted') AND i.repo = ANY(a.repos_due))
  );

-- name: BranchNoticeCheckConflictState :one
SELECT
    EXISTS(
        SELECT FROM (
            SELECT DISTINCT u.task_id::text AS task, u.branch
            FROM work_run u
            JOIN item i USING (task_id)
            JOIN current_plan p USING (task_id, plan_rev)
            JOIN part_progress a USING (task_id, plan_rev, part)
            WHERE i.repo = $1 AND i.branch = $2
              AND p.verdict = 'approve'
              AND (
                  u.ended_at IS NULL
                  OR (u.request_id = a.request_id AND a.state IN ('review', 'accepted') AND i.repo = ANY(a.repos_due))
              )
        ) active
        WHERE active.task = sqlc.arg(task_id)::text
          AND active.branch = sqlc.arg(work_branch)::text
    ) AS active,
    EXISTS(
        SELECT FROM message
        WHERE account = sqlc.arg(account)::text
          AND external_id = sqlc.arg(external_id)::text
    ) AS exists,
    COALESCE((
        SELECT MIN(m.id)
        FROM message m
        JOIN message_task mt ON mt.message_id = m.id
        WHERE m.account = sqlc.arg(account)::text
          AND mt.task_id::text = sqlc.arg(task_id)::text
    ), 0)::bigint AS root;
