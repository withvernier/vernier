-- name: OOBGetTaskIDByNumber :one
SELECT task_id
FROM item
WHERE number = sqlc.arg(number)::integer;

-- name: OOBCommitAlreadyTracked :one
SELECT COALESCE(
    EXISTS(SELECT 1 FROM git_oob_commit g WHERE g.repo = $1 AND g.branch = $2 AND g.commit_sha = $3)
    OR EXISTS(SELECT 1 FROM harness_merge_log m WHERE m.repo = $1 AND m.branch = $2 AND (m.applied_sha = $3 OR m.source_sha = $3)),
    false
)::boolean AS already_tracked;

-- name: OOBGetMessageByExternalID :one
SELECT id
FROM message
WHERE account = $1 AND external_id = $2;

-- name: OOBInsertCommit :execrows
INSERT INTO git_oob_commit (
    repo, branch, commit_sha, parent_sha, author, committed_at, subject,
    files, affected_c4, affected_specs, affected_adrs, active_task_overlaps,
    reflexion_ok, letter_id, status
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12,
    $13, $14, 'pending'
)
ON CONFLICT (repo, branch, commit_sha) DO NOTHING;

-- name: OOBGetCommitByID :one
SELECT id, repo, commit_sha, files, affected_c4, affected_specs, affected_adrs
FROM git_oob_commit
WHERE id = $1;

-- name: OOBGetLatestCommitBySHA :one
SELECT id, repo, commit_sha, files, affected_c4, affected_specs, affected_adrs
FROM git_oob_commit
WHERE commit_sha = $1
ORDER BY detected_at DESC, id DESC
LIMIT 1;

-- name: OOBUpdateCommitDrift :exec
UPDATE git_oob_commit
SET reflexion_ok = $1,
    affected_c4 = $2,
    affected_specs = $3,
    affected_adrs = $4,
    active_task_overlaps = $5
WHERE id = $6;

-- name: RefreshListPendingKnowledge :many
WITH candidates AS MATERIALIZED (
    SELECT x.task_id,
           i.number,
           plan.id AS plan_id,
           g.request_id,
           g.reviewed_commit,
           o.bundle
    FROM git_proof g
    JOIN part_state_projection x
      ON x.request_id = g.request_id
     AND x.active
     AND x.state = 'accepted'
    JOIN item i
      ON i.task_id = x.task_id
     AND i.repo = g.repo
     AND i.branch = g.branch
    JOIN task t
      ON t.id = x.task_id
     AND t.kind = 'work'
    JOIN task_plan_head h
      ON h.task_id = t.id
     AND h.current_verdict = 'approve'
    JOIN review_request r ON r.id = g.request_id
    JOIN review_request plan
      ON plan.task_id = r.task_id
     AND plan.plan_rev = r.plan_rev
     AND plan.part IS NULL
    JOIN desk_openspec o ON o.request_id = plan.id
    WHERE g.repo = $1
      AND g.branch = $2
      AND g.reviewed_commit = x.commits ->> g.repo
      AND NOT EXISTS (
          SELECT 1
          FROM knowledge_reviewed k
          WHERE k.repo = g.repo
            AND k.branch = g.branch
            AND k.reviewed_commit = g.reviewed_commit
            AND k.change_name = o.bundle ->> 'change'
      )
)
SELECT DISTINCT ON (c.reviewed_commit, c.bundle ->> 'change')
    COALESCE(c.number, 0)::integer AS number,
    c.plan_id,
    c.reviewed_commit,
    c.bundle
FROM candidates c
WHERE NOT EXISTS (
        SELECT 1
        FROM part_state_projection psp
        WHERE psp.task_id = c.task_id
          AND psp.active
          AND psp.state <> 'accepted'
      )
  AND NOT EXISTS (
        SELECT 1
        FROM part_state_projection psp
        CROSS JOIN LATERAL unnest(psp.required_checks) AS k
        WHERE psp.task_id = c.task_id
          AND psp.active
          AND NOT COALESCE((
              SELECT co.passed
              FROM check_attempt a
              LEFT JOIN check_outcome co ON co.attempt_id = a.id
              WHERE a.request_id = psp.request_id
                AND a.check_key = k
              ORDER BY a.id DESC
              LIMIT 1
          ), false)
      )
  AND NOT EXISTS (
        SELECT 1
        FROM part_state_projection psp
        CROSS JOIN LATERAL jsonb_each_text(psp.target_branches) AS tb(key, value)
        WHERE psp.task_id = c.task_id
          AND psp.active
          AND NOT EXISTS (
              SELECT 1
              FROM git_proof gp
              WHERE gp.request_id = psp.request_id
                AND gp.repo = tb.key
                AND gp.branch = tb.value
                AND gp.reviewed_commit = psp.commits ->> tb.key
          )
      )
ORDER BY c.reviewed_commit, c.bundle ->> 'change', c.request_id;

-- name: RefreshInsertKnowledgeReviewed :exec
INSERT INTO knowledge_reviewed (repo, branch, reviewed_commit, change_name, observed_head, letter_id)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING;

-- name: RefreshFindKnowledgeLetterThread :one
WITH candidates AS MATERIALIZED (
    SELECT l.id,
           l.status,
           m.thread_key,
           mt.task_id,
           i.number,
           h.task_id AS head_task_id,
           h.current_verdict
    FROM letter l
    JOIN message m ON m.id = l.id
    LEFT JOIN message_task mt ON mt.message_id = l.id
    LEFT JOIN task t ON t.id = mt.task_id
    LEFT JOIN item i ON i.task_id = t.id
    LEFT JOIN task_plan_head h ON h.task_id = t.id
    WHERE m.account = 'knowledge'
      AND NOT l.private
      AND l.title = $1
      AND EXISTS (
          SELECT 1
          FROM knowledge_reviewed k
          WHERE k.letter_id = l.id
            AND k.repo = $2
            AND k.branch = $3
      )
      AND (
          (i.repo = $2 AND i.branch = $3 AND t.closed_status IS NULL AND t.kind = 'work')
          OR (mt.task_id IS NULL AND l.status = 'pending')
      )
)
SELECT c.id, c.thread_key, COALESCE(c.task_id::text, '')::text AS task_id
FROM candidates c
WHERE (c.task_id IS NULL AND c.status = 'pending')
   OR (
       c.task_id IS NOT NULL
       AND (
           c.head_task_id IS NULL
           OR c.current_verdict IS DISTINCT FROM 'approve'
           OR NOT EXISTS (
               SELECT 1
               FROM part_state_projection psp
               WHERE psp.task_id = c.task_id
                 AND psp.active
           )
           OR EXISTS (
               SELECT 1
               FROM part_state_projection psp
               WHERE psp.task_id = c.task_id
                 AND psp.active
                 AND psp.state <> 'accepted'
           )
           OR EXISTS (
               SELECT 1
               FROM part_state_projection psp
               CROSS JOIN LATERAL unnest(psp.required_checks) AS k
               WHERE psp.task_id = c.task_id
                 AND psp.active
                 AND NOT COALESCE((
                     SELECT o.passed
                     FROM check_attempt a
                     LEFT JOIN check_outcome o ON o.attempt_id = a.id
                     WHERE a.request_id = psp.request_id
                       AND a.check_key = k
                     ORDER BY a.id DESC
                     LIMIT 1
                 ), false)
           )
           OR EXISTS (
               SELECT 1
               FROM part_state_projection psp
               CROSS JOIN LATERAL jsonb_each_text(psp.target_branches) AS tb(key, value)
               WHERE psp.task_id = c.task_id
                 AND psp.active
                 AND NOT EXISTS (
                     SELECT 1
                     FROM git_proof g
                     WHERE g.request_id = psp.request_id
                       AND g.repo = tb.key
                       AND g.branch = tb.value
                       AND g.reviewed_commit = psp.commits ->> tb.key
                 )
           )
       )
   )
ORDER BY c.number DESC NULLS LAST, c.id
LIMIT 1;

-- name: RefreshInsertKnowledgeLetter :one
WITH m AS (
    INSERT INTO message (account, thread_key, external_id)
    VALUES ('knowledge', COALESCE(NULLIF(sqlc.arg(thread_key)::text, ''), gen_random_uuid()::text), gen_random_uuid()::text)
    RETURNING id
)
INSERT INTO letter (id, sender, title, body, private, status)
SELECT id, 'Vernier', sqlc.arg(title)::text, sqlc.arg(body)::text, false, sqlc.arg(status)::text
FROM m
RETURNING id;

-- name: RefreshInsertMessageTask :exec
INSERT INTO message_task (message_id, task_id)
VALUES ($1, $2);

-- name: RefreshInsertReply :exec
INSERT INTO reply (letter_id, parent_id)
VALUES ($1, $2);
