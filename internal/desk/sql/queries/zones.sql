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
INSERT INTO run_telemetry (
    run_id, task_id, part, model,
    tokens_in, tokens_out, duration_ms, cost_usd,
    cached_tokens, cache_creation_tokens, dispatch_id, runner_profile, skill_sha, status,
    actor_kind, thinking_tokens, telemetry_status, ledger
)
VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8,
    GREATEST(sqlc.arg(cached_tokens)::bigint, 0),
    GREATEST(sqlc.arg(cache_creation_tokens)::bigint, 0),
    GREATEST(sqlc.arg(dispatch_id)::bigint, 0),
    sqlc.arg(runner_profile)::text,
    sqlc.arg(skill_sha)::text,
    sqlc.arg(status)::text,
    COALESCE(NULLIF(btrim(sqlc.arg(actor_kind)::text), ''), 'manual'),
    GREATEST(sqlc.arg(thinking_tokens)::bigint, 0),
    COALESCE(NULLIF(btrim(sqlc.arg(telemetry_status)::text), ''), 'unknown'),
    COALESCE(NULLIF(sqlc.arg(ledger)::jsonb, 'null'::jsonb), '{}'::jsonb)
)
ON CONFLICT (dispatch_id) WHERE dispatch_id > 0 DO UPDATE SET
    run_id = CASE WHEN EXCLUDED.run_id > 0 THEN EXCLUDED.run_id ELSE run_telemetry.run_id END,
    task_id = CASE WHEN EXCLUDED.task_id <> '' THEN EXCLUDED.task_id ELSE run_telemetry.task_id END,
    part = CASE WHEN EXCLUDED.part <> '' THEN EXCLUDED.part ELSE run_telemetry.part END,
    model = CASE WHEN EXCLUDED.model <> '' THEN EXCLUDED.model ELSE run_telemetry.model END,
    tokens_in = GREATEST(run_telemetry.tokens_in, EXCLUDED.tokens_in),
    tokens_out = GREATEST(run_telemetry.tokens_out, EXCLUDED.tokens_out),
    cached_tokens = GREATEST(run_telemetry.cached_tokens, EXCLUDED.cached_tokens),
    cache_creation_tokens = GREATEST(run_telemetry.cache_creation_tokens, EXCLUDED.cache_creation_tokens),
    thinking_tokens = GREATEST(run_telemetry.thinking_tokens, EXCLUDED.thinking_tokens),
    duration_ms = GREATEST(run_telemetry.duration_ms, EXCLUDED.duration_ms),
    cost_usd = GREATEST(run_telemetry.cost_usd, EXCLUDED.cost_usd),
    runner_profile = CASE WHEN EXCLUDED.runner_profile <> '' THEN EXCLUDED.runner_profile ELSE run_telemetry.runner_profile END,
    skill_sha = CASE WHEN EXCLUDED.skill_sha <> '' THEN EXCLUDED.skill_sha ELSE run_telemetry.skill_sha END,
    status = CASE WHEN EXCLUDED.status <> '' THEN EXCLUDED.status ELSE run_telemetry.status END,
    actor_kind = CASE WHEN EXCLUDED.actor_kind <> '' THEN EXCLUDED.actor_kind ELSE run_telemetry.actor_kind END,
    telemetry_status = CASE
        WHEN run_telemetry.telemetry_status IN ('complete', 'partial') AND EXCLUDED.telemetry_status IN ('interrupted', 'pre_launch_failed', 'unknown') THEN run_telemetry.telemetry_status
        WHEN EXCLUDED.telemetry_status <> 'unknown' THEN EXCLUDED.telemetry_status
        ELSE run_telemetry.telemetry_status
    END,
    ledger = CASE WHEN EXCLUDED.ledger <> '{}'::jsonb THEN EXCLUDED.ledger ELSE run_telemetry.ledger END
RETURNING id, run_id, task_id, part, model, tokens_in, tokens_out, duration_ms, cost_usd, created_at, cached_tokens, cache_creation_tokens, dispatch_id, runner_profile, skill_sha, status, actor_kind, thinking_tokens, telemetry_status, ledger;

-- name: ZoneListTelemetry :many
SELECT id, run_id, task_id, part, model, tokens_in, tokens_out, duration_ms, cost_usd, created_at, cached_tokens, cache_creation_tokens, dispatch_id, runner_profile, skill_sha, status, actor_kind, thinking_tokens, telemetry_status, ledger
FROM run_telemetry
WHERE (sqlc.arg(task_id)::text = '' OR task_id = sqlc.arg(task_id)::text)
  AND (sqlc.arg(run_id)::bigint = 0 OR run_id = sqlc.arg(run_id)::bigint)
ORDER BY created_at DESC, id DESC;
