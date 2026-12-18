-- Queries for internal/desk/review_artifacts.go (VRN-437 Acceptance Proof)

-- name: ReviewArtifactUpsertBlob :exec
INSERT INTO desk_blobs (sha256, media_type, size_bytes, data)
VALUES ($1, $2, $3, $4)
ON CONFLICT (sha256) DO NOTHING;

-- name: ReviewArtifactGetRunMeta :one
SELECT u.id,
       COALESCE(u.request_id, 0)::bigint AS request_id,
       ('VRN-' || i.number)::text AS task_key,
       u.part::text AS part_key
FROM work_run u
JOIN item i ON i.task_id = u.task_id
WHERE u.id = $1;

-- name: ReviewArtifactGetRequestMeta :one
SELECT r.id,
       ('VRN-' || i.number)::text AS task_key,
       COALESCE(r.part, '')::text AS part_key
FROM review_request r
JOIN item i ON i.task_id = r.task_id
WHERE r.id = $1;

-- name: ReviewArtifactCountByRequest :one
SELECT count(*)::bigint
FROM review_artifacts
WHERE request_id = $1;

-- name: ReviewArtifactCountByRun :one
SELECT count(*)::bigint
FROM review_artifacts
WHERE run_id = $1;

-- name: ReviewArtifactInsert :one
INSERT INTO review_artifacts (
    request_id, run_id, task_key, part_key, tree_sha,
    kind, provenance, caption, group_key, variant,
    media_type, size_bytes, blob_sha256
) VALUES (
    NULLIF(sqlc.arg(request_id)::bigint, 0),
    NULLIF(sqlc.arg(run_id)::bigint, 0),
    sqlc.arg(task_key)::text,
    sqlc.arg(part_key)::text,
    sqlc.arg(tree_sha)::text,
    sqlc.arg(kind)::text,
    sqlc.arg(provenance)::text,
    sqlc.arg(caption)::text,
    sqlc.arg(group_key)::text,
    sqlc.arg(variant)::text,
    sqlc.arg(media_type)::text,
    sqlc.arg(size_bytes)::bigint,
    sqlc.arg(blob_sha256)::text
)
RETURNING id,
          COALESCE(request_id, 0)::bigint AS request_id,
          COALESCE(run_id, 0)::bigint AS run_id,
          task_key, part_key, tree_sha, kind, provenance,
          caption, group_key, variant, media_type, size_bytes,
          blob_sha256, created_at;

-- name: ReviewArtifactListByRequest :many
SELECT a.id,
       COALESCE(a.request_id, 0)::bigint AS request_id,
       COALESCE(a.run_id, 0)::bigint AS run_id,
       a.task_key, a.part_key, a.tree_sha, a.kind, a.provenance,
       a.caption, a.group_key, a.variant, a.media_type, a.size_bytes,
       a.blob_sha256, a.created_at
FROM review_artifacts a
WHERE a.request_id = sqlc.arg(request_id)::bigint
   OR a.run_id IN (
       SELECT u.id
       FROM work_run u
       WHERE u.request_id = sqlc.arg(request_id)::bigint
   )
   OR EXISTS (
       SELECT 1
       FROM review_request r
       JOIN item i ON i.task_id = r.task_id
       JOIN review_scenario_evidence e ON e.request_id = r.id
       WHERE r.id = sqlc.arg(request_id)::bigint
         AND e.tree_sha <> ''
         AND a.task_key = ('VRN-' || i.number)
         AND a.part_key = COALESCE(r.part, '')
         AND a.tree_sha = e.tree_sha
   )
ORDER BY a.id ASC;

-- name: ReviewArtifactListByRun :many
SELECT id,
       COALESCE(request_id, 0)::bigint AS request_id,
       COALESCE(run_id, 0)::bigint AS run_id,
       task_key, part_key, tree_sha, kind, provenance,
       caption, group_key, variant, media_type, size_bytes,
       blob_sha256, created_at
FROM review_artifacts
WHERE run_id = $1
ORDER BY id ASC;

-- name: ReviewArtifactGetContent :one
SELECT a.id, a.media_type, a.size_bytes, a.blob_sha256, b.data
FROM review_artifacts a
JOIN desk_blobs b ON b.sha256 = a.blob_sha256
WHERE a.id = $1;
