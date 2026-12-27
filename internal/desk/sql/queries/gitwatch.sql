-- name: GitWatchListPendingCommits :many
WITH candidates AS MATERIALIZED (
    SELECT psp.task_id, psp.request_id, psp.commits ->> i.repo AS sha
    FROM item i
    JOIN task t ON t.id = i.task_id
    JOIN task_plan_head h ON h.task_id = t.id
    JOIN part_state_projection psp ON psp.task_id = t.id
    WHERE i.repo = $1
      AND i.branch = $2
      AND t.kind = 'work'
      AND h.current_verdict = 'approve'
      AND psp.active
      AND psp.state = 'accepted'
      AND psp.request_id IS NOT NULL
      AND psp.target_branches ->> i.repo = i.branch
      AND NOT EXISTS (
          SELECT 1
          FROM git_proof g
          WHERE g.request_id = psp.request_id
            AND g.repo = i.repo
            AND g.branch = i.branch
            AND g.reviewed_commit = psp.commits ->> i.repo
      )
)
SELECT DISTINCT COALESCE(c.sha, '')::text AS sha
FROM candidates c
WHERE NOT EXISTS (
        SELECT 1
        FROM part_state_projection other_p
        WHERE other_p.task_id = c.task_id
          AND other_p.active
          AND other_p.state <> 'accepted'
      )
  AND NOT EXISTS (
        SELECT 1
        FROM part_state_projection other_p
        CROSS JOIN LATERAL unnest(other_p.required_checks) AS k
        WHERE other_p.task_id = c.task_id
          AND other_p.active
          AND NOT COALESCE((
              SELECT o.passed
              FROM check_attempt a
              LEFT JOIN check_outcome o ON o.attempt_id = a.id
              WHERE a.request_id = other_p.request_id
                AND a.check_key = k
              ORDER BY a.id DESC
              LIMIT 1
          ), false)
      );

-- name: GitWatchInsertGitProofs :execrows
WITH candidates AS MATERIALIZED (
    SELECT psp.task_id, psp.request_id, psp.commits ->> i.repo AS sha
    FROM item i
    JOIN task t ON t.id = i.task_id
    JOIN task_plan_head h ON h.task_id = t.id
    JOIN part_state_projection psp ON psp.task_id = t.id
    WHERE i.repo = $1
      AND i.branch = $2
      AND t.kind = 'work'
      AND h.current_verdict = 'approve'
      AND psp.active
      AND psp.state = 'accepted'
      AND psp.request_id IS NOT NULL
      AND psp.target_branches ->> i.repo = i.branch
      AND psp.commits ->> i.repo = ANY(sqlc.arg(reviewed)::text[])
      AND NOT EXISTS (
          SELECT 1
          FROM git_proof g
          WHERE g.request_id = psp.request_id
            AND g.repo = i.repo
            AND g.branch = i.branch
            AND g.reviewed_commit = psp.commits ->> i.repo
      )
),
seen AS (
    SELECT r.sha, h.head
    FROM unnest(sqlc.arg(reviewed)::text[]) WITH ORDINALITY AS r(sha, ord)
    JOIN unnest(sqlc.arg(heads)::text[]) WITH ORDINALITY AS h(head, ord) USING (ord)
)
INSERT INTO git_proof (request_id, repo, branch, reviewed_commit, observed_head, evidence_ref)
SELECT c.request_id, $1, $2, c.sha, seen.head, 'git merge-base --is-ancestor'
FROM candidates c
JOIN seen USING (sha)
WHERE NOT EXISTS (
        SELECT 1
        FROM part_state_projection other_p
        WHERE other_p.task_id = c.task_id
          AND other_p.active
          AND other_p.state <> 'accepted'
      )
  AND NOT EXISTS (
        SELECT 1
        FROM part_state_projection other_p
        CROSS JOIN LATERAL unnest(other_p.required_checks) AS k
        WHERE other_p.task_id = c.task_id
          AND other_p.active
          AND NOT COALESCE((
              SELECT o.passed
              FROM check_attempt a
              LEFT JOIN check_outcome o ON o.attempt_id = a.id
              WHERE a.request_id = other_p.request_id
                AND a.check_key = k
              ORDER BY a.id DESC
              LIMIT 1
          ), false)
      )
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
WITH candidates AS MATERIALIZED (
    SELECT psp.task_id, psp.request_id
    FROM item i
    JOIN task t ON t.id = i.task_id
    JOIN task_plan_head h ON h.task_id = t.id
    JOIN part_state_projection psp ON psp.task_id = t.id
    WHERE i.repo = $1
      AND i.branch = $2
      AND t.kind = 'work'
      AND h.current_verdict = 'approve'
      AND psp.active
      AND psp.state = 'accepted'
      AND psp.request_id IS NOT NULL
      AND psp.target_branches ->> i.repo = i.branch
      AND psp.commits ->> i.repo = ANY(sqlc.arg(commits)::text[])
      AND NOT EXISTS (
          SELECT 1
          FROM git_proof g
          WHERE g.request_id = psp.request_id
            AND g.repo = i.repo
            AND g.branch = i.branch
            AND g.reviewed_commit = psp.commits ->> i.repo
      )
)
SELECT r.id AS request_id, r.task_id
FROM candidates c
JOIN review_request r ON r.id = c.request_id
WHERE NOT EXISTS (
        SELECT 1
        FROM part_state_projection other_p
        WHERE other_p.task_id = c.task_id
          AND other_p.active
          AND other_p.state <> 'accepted'
      )
  AND NOT EXISTS (
        SELECT 1
        FROM part_state_projection other_p
        CROSS JOIN LATERAL unnest(other_p.required_checks) AS k
        WHERE other_p.task_id = c.task_id
          AND other_p.active
          AND NOT COALESCE((
              SELECT o.passed
              FROM check_attempt a
              LEFT JOIN check_outcome o ON o.attempt_id = a.id
              WHERE a.request_id = other_p.request_id
                AND a.check_key = k
              ORDER BY a.id DESC
              LIMIT 1
          ), false)
      )
ORDER BY r.id;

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
JOIN item i ON i.task_id = u.task_id
JOIN task_plan_head h
  ON h.task_id = u.task_id
 AND h.current_plan_rev = u.plan_rev
 AND h.current_verdict = 'approve'
JOIN part_state_projection a
  ON a.task_id = u.task_id
 AND a.plan_rev = u.plan_rev
 AND a.part = u.part
 AND a.active
WHERE i.repo = $1 AND i.branch = $2
  AND (
      u.ended_at IS NULL
      OR (
          u.request_id = a.request_id
          AND a.state IN ('review', 'accepted')
          AND EXISTS (
              SELECT 1
              FROM jsonb_each_text(a.target_branches) AS tb(key, value)
              WHERE tb.key = i.repo
                AND NOT EXISTS (
                    SELECT 1
                    FROM git_proof g
                    WHERE g.request_id = a.request_id
                      AND g.repo = tb.key
                      AND g.branch = tb.value
                      AND g.reviewed_commit = a.commits ->> tb.key
                )
          )
      )
  );

-- name: BranchNoticeCheckConflictState :one
SELECT
    EXISTS(
        SELECT 1
        FROM work_run u
        JOIN item i ON i.task_id = u.task_id
        JOIN task_plan_head h
          ON h.task_id = u.task_id
         AND h.current_plan_rev = u.plan_rev
         AND h.current_verdict = 'approve'
        JOIN part_state_projection a
          ON a.task_id = u.task_id
         AND a.plan_rev = u.plan_rev
         AND a.part = u.part
         AND a.active
        WHERE i.repo = $1 AND i.branch = $2
          AND u.task_id::text = sqlc.arg(task_id)::text
          AND u.branch = sqlc.arg(work_branch)::text
          AND (
              u.ended_at IS NULL
              OR (
                  u.request_id = a.request_id
                  AND a.state IN ('review', 'accepted')
                  AND EXISTS (
                      SELECT 1
                      FROM jsonb_each_text(a.target_branches) AS tb(key, value)
                      WHERE tb.key = i.repo
                        AND NOT EXISTS (
                            SELECT 1
                            FROM git_proof g
                            WHERE g.request_id = a.request_id
                              AND g.repo = tb.key
                              AND g.branch = tb.value
                              AND g.reviewed_commit = a.commits ->> tb.key
                        )
                  )
              )
          )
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
