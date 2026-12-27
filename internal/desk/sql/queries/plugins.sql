-- Queries for out-of-process plugin trust pins, configs, and AEAD secrets (ADR-0064).
-- Callers MUST enforce operator-only ACL for management APIs and never expose secret
-- ciphertext or nonce to HTTP/UI surfaces.

-- name: PluginUpsertTrustPin :one
INSERT INTO plugin_trust_pin (
    project_id, plugin_id, version, binary_sha256, tool_schema_sha256, permissions_digest, state, approved_by
) VALUES (
    sqlc.arg(project_id), sqlc.arg(plugin_id), sqlc.arg(version), sqlc.arg(binary_sha256),
    sqlc.arg(tool_schema_sha256), sqlc.arg(permissions_digest), sqlc.arg(state), sqlc.arg(approved_by)
)
ON CONFLICT (project_id, plugin_id) DO UPDATE SET
    version = EXCLUDED.version,
    binary_sha256 = EXCLUDED.binary_sha256,
    tool_schema_sha256 = EXCLUDED.tool_schema_sha256,
    permissions_digest = EXCLUDED.permissions_digest,
    state = EXCLUDED.state,
    approved_by = EXCLUDED.approved_by,
    approved_at = now(),
    updated_at = now()
RETURNING project_id, plugin_id, version, binary_sha256, tool_schema_sha256, permissions_digest, state, approved_by, approved_at, updated_at;

-- name: PluginGetTrustPin :one
SELECT project_id, plugin_id, version, binary_sha256, tool_schema_sha256, permissions_digest, state, approved_by, approved_at, updated_at
FROM plugin_trust_pin
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id);

-- name: PluginListTrustPins :many
SELECT project_id, plugin_id, version, binary_sha256, tool_schema_sha256, permissions_digest, state, approved_by, approved_at, updated_at
FROM plugin_trust_pin
WHERE project_id = sqlc.arg(project_id)
ORDER BY plugin_id ASC;

-- name: PluginUpdateTrustPinState :one
UPDATE plugin_trust_pin
SET state = sqlc.arg(state), updated_at = now()
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id)
RETURNING project_id, plugin_id, version, binary_sha256, tool_schema_sha256, permissions_digest, state, approved_by, approved_at, updated_at;

-- name: PluginDeleteTrustPin :execrows
DELETE FROM plugin_trust_pin
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id);

-- name: PluginUpsertConfig :one
INSERT INTO plugin_config (
    project_id, plugin_id, enabled, config_json, config_sha256, updated_by
) VALUES (
    sqlc.arg(project_id), sqlc.arg(plugin_id), sqlc.arg(enabled),
    sqlc.arg(config_json), sqlc.arg(config_sha256), sqlc.arg(updated_by)
)
ON CONFLICT (project_id, plugin_id) DO UPDATE SET
    enabled = EXCLUDED.enabled,
    config_json = EXCLUDED.config_json,
    config_sha256 = EXCLUDED.config_sha256,
    updated_by = EXCLUDED.updated_by,
    updated_at = now()
RETURNING project_id, plugin_id, enabled, config_json, config_sha256, updated_by, created_at, updated_at;

-- name: PluginGetConfig :one
SELECT project_id, plugin_id, enabled, config_json, config_sha256, updated_by, created_at, updated_at
FROM plugin_config
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id);

-- name: PluginListConfigs :many
SELECT project_id, plugin_id, enabled, config_json, config_sha256, updated_by, created_at, updated_at
FROM plugin_config
WHERE project_id = sqlc.arg(project_id)
ORDER BY plugin_id ASC;

-- name: PluginSetEnabled :one
UPDATE plugin_config
SET enabled = sqlc.arg(enabled), updated_by = sqlc.arg(updated_by), updated_at = now()
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id)
RETURNING project_id, plugin_id, enabled, config_json, config_sha256, updated_by, created_at, updated_at;

-- name: PluginDeleteConfig :execrows
DELETE FROM plugin_config
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id);

-- name: PluginUpsertEncryptedSecret :one
INSERT INTO plugin_encrypted_secret (
    project_id, plugin_id, field_name, key_id, nonce, ciphertext, updated_by
) VALUES (
    sqlc.arg(project_id), sqlc.arg(plugin_id), sqlc.arg(field_name),
    sqlc.arg(key_id), sqlc.arg(nonce), sqlc.arg(ciphertext), sqlc.arg(updated_by)
)
ON CONFLICT (project_id, plugin_id, field_name) DO UPDATE SET
    key_id = EXCLUDED.key_id,
    nonce = EXCLUDED.nonce,
    ciphertext = EXCLUDED.ciphertext,
    updated_by = EXCLUDED.updated_by,
    updated_at = now()
RETURNING project_id, plugin_id, field_name, key_id, updated_by, created_at, updated_at;

-- name: PluginGetEncryptedSecret :one
SELECT project_id, plugin_id, field_name, key_id, nonce, ciphertext, updated_by, created_at, updated_at
FROM plugin_encrypted_secret
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id) AND field_name = sqlc.arg(field_name);

-- name: PluginListEncryptedSecrets :many
SELECT project_id, plugin_id, field_name, key_id, nonce, ciphertext, updated_by, created_at, updated_at
FROM plugin_encrypted_secret
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id)
ORDER BY field_name ASC;

-- name: PluginListSecretStatuses :many
SELECT project_id, plugin_id, field_name, key_id, true::boolean AS configured, updated_by, created_at, updated_at
FROM plugin_encrypted_secret
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id)
ORDER BY field_name ASC;

-- name: PluginDeleteEncryptedSecret :execrows
DELETE FROM plugin_encrypted_secret
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id) AND field_name = sqlc.arg(field_name);

-- name: TelegramStateGet :one
SELECT project_id, plugin_id, poll_offset, corr_map, seen_decisions, updated_at
FROM telegram_bridge_state
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id);

-- name: TelegramStateUpsert :one
INSERT INTO telegram_bridge_state (
    project_id, plugin_id, poll_offset, corr_map, seen_decisions
) VALUES (
    sqlc.arg(project_id), sqlc.arg(plugin_id), sqlc.arg(poll_offset),
    sqlc.arg(corr_map), sqlc.arg(seen_decisions)
)
ON CONFLICT (project_id, plugin_id) DO UPDATE SET
    poll_offset = GREATEST(telegram_bridge_state.poll_offset, EXCLUDED.poll_offset),
    corr_map = EXCLUDED.corr_map,
    seen_decisions = EXCLUDED.seen_decisions,
    updated_at = now()
RETURNING project_id, plugin_id, poll_offset, corr_map, seen_decisions, updated_at;

-- name: TelegramStateAdvanceOffset :one
INSERT INTO telegram_bridge_state (
    project_id, plugin_id, poll_offset
) VALUES (
    sqlc.arg(project_id), sqlc.arg(plugin_id), sqlc.arg(poll_offset)
)
ON CONFLICT (project_id, plugin_id) DO UPDATE SET
    poll_offset = GREATEST(telegram_bridge_state.poll_offset, EXCLUDED.poll_offset),
    updated_at = now()
RETURNING project_id, plugin_id, poll_offset, corr_map, seen_decisions, updated_at;

-- name: TelegramStateDelete :execrows
DELETE FROM telegram_bridge_state
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id);

-- name: PluginBridgeStateGet :one
SELECT cursor, corr_map, seen_decisions, metadata, updated_at
FROM plugin_bridge_state
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id);

-- name: PluginBridgeStateUpsert :one
INSERT INTO plugin_bridge_state (
    project_id, plugin_id, cursor, corr_map, seen_decisions, metadata
) VALUES (
    sqlc.arg(project_id), sqlc.arg(plugin_id), sqlc.arg(cursor),
    sqlc.arg(corr_map), sqlc.arg(seen_decisions), sqlc.arg(metadata)
)
ON CONFLICT (project_id, plugin_id) DO UPDATE SET
    cursor = CASE
        WHEN EXCLUDED.cursor = '' THEN plugin_bridge_state.cursor
        WHEN plugin_bridge_state.cursor ~ '^(0|[1-9][0-9]*)$'
            AND EXCLUDED.cursor ~ '^(0|[1-9][0-9]*)$'
            THEN GREATEST(plugin_bridge_state.cursor::numeric, EXCLUDED.cursor::numeric)::text
        ELSE EXCLUDED.cursor
    END,
    corr_map = EXCLUDED.corr_map,
    seen_decisions = EXCLUDED.seen_decisions,
    metadata = EXCLUDED.metadata,
    updated_at = now()
RETURNING cursor, corr_map, seen_decisions, metadata, updated_at;

-- name: PluginBridgeStateUpdateCursor :one
INSERT INTO plugin_bridge_state (
    project_id, plugin_id, cursor
) VALUES (
    sqlc.arg(project_id), sqlc.arg(plugin_id), sqlc.arg(cursor)
)
ON CONFLICT (project_id, plugin_id) DO UPDATE SET
    cursor = CASE
        WHEN EXCLUDED.cursor = '' THEN plugin_bridge_state.cursor
        WHEN plugin_bridge_state.cursor ~ '^(0|[1-9][0-9]*)$'
            AND EXCLUDED.cursor ~ '^(0|[1-9][0-9]*)$'
            THEN GREATEST(plugin_bridge_state.cursor::numeric, EXCLUDED.cursor::numeric)::text
        ELSE EXCLUDED.cursor
    END,
    updated_at = now()
RETURNING cursor, corr_map, seen_decisions, metadata, updated_at;

-- name: PluginBridgeStateDelete :execrows
DELETE FROM plugin_bridge_state
WHERE project_id = sqlc.arg(project_id) AND plugin_id = sqlc.arg(plugin_id);
