-- name: OOBListActiveTaskScopes :many
SELECT u.task_id, COALESCE(i.number, 0)::integer AS number, COALESCE(u.allowed_paths, b.paths, '[]'::jsonb)::jsonb AS paths
FROM work_run u
JOIN item i USING (task_id)
LEFT JOIN desk_scope b USING (task_id, plan_rev, part)
WHERE u.ended_at IS NULL AND i.repo = $1
ORDER BY i.number ASC, u.id ASC;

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
SELECT DISTINCT ON (g.reviewed_commit, o.bundle ->> 'change')
    COALESCE(i.number, 0)::integer AS number, plan.id AS plan_id, g.reviewed_commit, o.bundle
FROM git_proof g
JOIN current_part x ON x.request_id = g.request_id AND x.state = 'accepted'
JOIN work_progress w ON w.task_id = x.task_id AND w.state = 'evidence_complete'
JOIN item i ON i.task_id = x.task_id AND i.repo = g.repo AND i.branch = g.branch
JOIN review_request r ON r.id = g.request_id
JOIN review_request plan ON plan.task_id = r.task_id AND plan.plan_rev = r.plan_rev AND plan.part IS NULL
JOIN desk_openspec o ON o.request_id = plan.id
WHERE g.repo = $1 AND g.branch = $2 AND g.reviewed_commit = x.commits ->> g.repo
  AND NOT EXISTS (
      SELECT FROM knowledge_reviewed k
      WHERE k.repo = g.repo AND k.branch = g.branch
        AND k.reviewed_commit = g.reviewed_commit
        AND k.change_name = o.bundle ->> 'change'
  )
ORDER BY g.reviewed_commit, o.bundle ->> 'change', g.request_id;

-- name: RefreshInsertKnowledgeReviewed :exec
INSERT INTO knowledge_reviewed (repo, branch, reviewed_commit, change_name, observed_head, letter_id)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING;

-- name: RefreshFindKnowledgeLetterThread :one
SELECT l.id, m.thread_key, COALESCE(mt.task_id::text, '')::text AS task_id
FROM letter l
JOIN message m ON m.id = l.id
LEFT JOIN message_task mt ON mt.message_id = l.id
LEFT JOIN task t ON t.id = mt.task_id
LEFT JOIN item i ON i.task_id = t.id
LEFT JOIN work_progress wp ON wp.task_id = t.id
WHERE m.account = 'knowledge' AND NOT l.private AND l.title = $1
  AND EXISTS (
      SELECT FROM knowledge_reviewed k
      WHERE k.letter_id = l.id AND k.repo = $2 AND k.branch = $3
  )
  AND (
      (i.repo = $2 AND i.branch = $3 AND t.closed_status IS NULL AND wp.state <> 'evidence_complete')
      OR (mt.task_id IS NULL AND l.status = 'pending')
  )
ORDER BY i.number DESC NULLS LAST, l.id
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
