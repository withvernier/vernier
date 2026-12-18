-- Queries from internal/desk/commands.go, merge_background.go, and publication.go

-- name: CommandReserve :one
INSERT INTO desk_commands (command_id, actor, operation, request_sha256, status)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (command_id) DO NOTHING
RETURNING command_id;

-- name: CommandMarkFailed :exec
UPDATE desk_commands
SET status = $2, error_text = $3, updated_at = now()
WHERE command_id = $1;

-- name: CommandMarkSucceeded :exec
UPDATE desk_commands
SET status = $2, result_json = $3, error_text = '', updated_at = now()
WHERE command_id = $1;

-- name: CommandGetRecord :one
SELECT command_id, actor, operation, request_sha256, status, result_json, error_text
FROM desk_commands
WHERE command_id = $1;

-- name: CommandReconcileReservedMerges :exec
UPDATE desk_commands
SET status = sqlc.arg(next_status)::text,
    error_text = sqlc.arg(error_text)::text,
    updated_at = now()
WHERE operation = 'git_merge'
  AND status = sqlc.arg(expected_status)::text;

-- name: CommandMarkReservedUncertain :exec
UPDATE desk_commands
SET status = sqlc.arg(next_status)::text,
    error_text = sqlc.arg(error_text)::text,
    updated_at = now()
WHERE command_id = sqlc.arg(command_id)::text
  AND status = sqlc.arg(expected_status)::text;

-- name: PubInsertJiraCommentDraft :exec
INSERT INTO jira_comment (request_id, server, issue, body, status)
VALUES ($1, $2, $3, $4, 'draft');

-- name: PubClaimJiraComment :one
UPDATE jira_comment j
SET status = 'unknown'
FROM review_request r
WHERE j.request_id = $1
  AND r.id = j.request_id
  AND r.part IS NOT NULL
  AND j.server = $2
  AND j.status = 'draft'
RETURNING j.request_id;

-- name: PubGetClaimedJiraComment :one
SELECT issue, body
FROM jira_comment
WHERE request_id = $1
  AND status = 'unknown'
  AND server = $2;

-- name: PubMarkJiraCommentSent :exec
UPDATE jira_comment
SET status = 'sent', comment_id = $2
WHERE request_id = $1;
