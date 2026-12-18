-- Queries for review_diff_comment (inline diff remarks saved on L3 return)

-- name: SubmitGetReviewCommits :one
SELECT commits
FROM review_request
WHERE id = $1;

-- name: SubmitInsertReviewDiffComment :exec
INSERT INTO review_diff_comment (
    request_id, file_path, line_number, line_key, commit_sha, body, author
) VALUES ($1, $2, $3, $4, $5, $6, $7);
