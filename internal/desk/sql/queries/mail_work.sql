-- Queries from internal/desk/work.go and internal/desk/decisions.go

-- name: WorkInsertTask :one
INSERT INTO task (id, parent_id, kind, title, owner_id, proposal_id)
VALUES (
    gen_random_uuid(),
    NULLIF(sqlc.arg(parent_id)::text, '')::uuid,
    sqlc.arg(kind)::text,
    sqlc.arg(title)::text,
    'local',
    NULLIF(sqlc.arg(proposal_id)::text, '')
)
RETURNING id::text AS id;

-- name: WorkInsertItem :exec
INSERT INTO item (task_id, repo, branch)
VALUES ($1, $2, $3);

-- name: WorkGetApprovedPartForSubmit :one
SELECT p.plan_rev, i.repo, o.bundle, pp.required_checks
FROM current_plan p
JOIN item i USING (task_id)
JOIN current_part a USING (task_id, plan_rev)
JOIN plan_part pp USING (task_id, plan_rev, part)
LEFT JOIN desk_openspec o ON o.request_id = p.request_id
WHERE p.task_id = $1
  AND p.verdict = 'approve'
  AND a.part = $2;

-- name: WorkInsertResultReviewRequest :one
INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
VALUES ($1, $2, $3, 'local', 'local', $4, $5)
RETURNING id;

-- name: WorkInsertSubmission :exec
INSERT INTO submission (request_id, body)
VALUES ($1, $2);

-- name: WorkInsertDecision :exec
INSERT INTO decision (request_id, actor_id, verdict, reason)
VALUES ($1, 'local', $2, $3);

-- name: WorkListMergeDueItems :many
SELECT p.request_id, i.repo, (p.commits ->> i.repo)::text AS sha
FROM part_progress p
JOIN item i USING (task_id)
JOIN work_progress w USING (task_id)
WHERE p.task_id = $1
  AND w.state = 'merge_due'
  AND cardinality(p.repos_due) > 0;

-- name: WorkInsertGitProof :exec
INSERT INTO git_proof (request_id, repo, branch, reviewed_commit, observed_head, evidence_ref)
VALUES ($1, $2, $3, $4, $5, 'git merge-base --is-ancestor');

-- name: DecisionsCountEligibleParts :one
SELECT count(*) AS eligible
FROM inbox i
WHERE i.task_id::text = sqlc.arg(task_id)::text
  AND i.id = ANY(sqlc.arg(request_ids)::bigint[])
  AND i.part IS NOT NULL
  AND i.reviewer = 'local'
  AND NOT EXISTS (
      SELECT 1 FROM jira_comment j WHERE j.request_id = i.id
  );
