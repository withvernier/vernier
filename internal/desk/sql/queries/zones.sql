-- Context zones, content-addressed blobs, telemetry, and Team Hub sync snapshot queries
-- Source: internal/desk/zones.go
-- Note: Desk revision reads reuse GetDeskRev from meta.sql.

-- name: ZoneBlobHasRestrictedRef :one
SELECT (
    EXISTS(
        SELECT 1
        FROM context_zones
        WHERE blob_sha256 = sqlc.arg(blob_sha256)::text
          AND zone = 'private'
    ) OR EXISTS(
        SELECT 1
        FROM message_provenance
        WHERE sanitized_blob_sha256 = sqlc.arg(blob_sha256)::text
          AND (confidentiality = 'private' OR integrity = 'untrusted')
    )
)::boolean AS has_restricted;

-- name: ZoneBlobHasPublicRef :one
SELECT (
    EXISTS(
        SELECT 1
        FROM context_zones
        WHERE blob_sha256 = sqlc.arg(blob_sha256)::text
          AND zone IN ('confirmed', 'derived')
    ) OR EXISTS(
        SELECT 1
        FROM message_provenance
        WHERE sanitized_blob_sha256 = sqlc.arg(blob_sha256)::text
          AND confidentiality = 'public'
          AND integrity = 'trusted'
    )
)::boolean AS has_public;

-- name: ZoneInsertBlob :execrows
INSERT INTO desk_blobs (sha256, media_type, size_bytes, data)
VALUES ($1, $2, $3, $4)
ON CONFLICT (sha256) DO NOTHING;

-- name: ZoneGetBlobMeta :one
SELECT sha256, media_type, size_bytes
FROM desk_blobs
WHERE sha256 = $1;

-- name: ZoneGetBlob :one
SELECT media_type, size_bytes, data, created_at
FROM desk_blobs
WHERE sha256 = $1;

-- name: ZoneBlobExists :one
SELECT EXISTS(
    SELECT 1
    FROM desk_blobs
    WHERE sha256 = $1
)::boolean AS exists;

-- name: ZoneUpsertContextZone :one
INSERT INTO context_zones (zone, entity_type, entity_key, title, body, blob_sha256, metadata)
VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb)
ON CONFLICT (zone, entity_type, entity_key) DO UPDATE SET
    title = EXCLUDED.title,
    body = EXCLUDED.body,
    blob_sha256 = EXCLUDED.blob_sha256,
    metadata = EXCLUDED.metadata,
    updated_at = now()
RETURNING id, zone, entity_type, entity_key, title, body, blob_sha256, metadata, updated_at;

-- name: ZoneListByZone :many
SELECT id, zone, entity_type, entity_key, title, body, blob_sha256, metadata, updated_at
FROM context_zones
WHERE zone = $1
ORDER BY entity_type ASC, entity_key ASC, id ASC;

-- name: ZoneListExcludingZone :many
SELECT id, zone, entity_type, entity_key, title, body, blob_sha256, metadata, updated_at
FROM context_zones
WHERE zone <> $1
ORDER BY zone ASC, entity_type ASC, entity_key ASC, id ASC;

-- name: ZoneListAll :many
SELECT id, zone, entity_type, entity_key, title, body, blob_sha256, metadata, updated_at
FROM context_zones
ORDER BY zone ASC, entity_type ASC, entity_key ASC, id ASC;

-- name: ZoneListForSyncSnapshot :many
SELECT entity_type, entity_key, title, body, blob_sha256, metadata
FROM context_zones
WHERE zone = $1
ORDER BY entity_type ASC, entity_key ASC, id ASC;

-- name: ZoneInsertTelemetry :one
INSERT INTO run_telemetry (run_id, task_id, part, model, tokens_in, tokens_out, duration_ms, cost_usd)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING id, run_id, task_id, part, model, tokens_in, tokens_out, duration_ms, cost_usd, created_at, cached_tokens, cache_creation_tokens, dispatch_id, runner_profile, skill_sha, status;

-- name: ZoneListTelemetry :many
SELECT id, run_id, task_id, part, model, tokens_in, tokens_out, duration_ms, cost_usd, created_at, cached_tokens, cache_creation_tokens, dispatch_id, runner_profile, skill_sha, status
FROM run_telemetry
WHERE (sqlc.arg(task_id)::text = '' OR task_id = sqlc.arg(task_id)::text)
  AND (sqlc.arg(run_id)::bigint = 0 OR run_id = sqlc.arg(run_id)::bigint)
ORDER BY created_at DESC, id DESC;
