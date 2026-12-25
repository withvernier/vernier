-- Queries for External MCP domain (R3: mcp_bound_actions.go, mcp_external_store.go, mcp.go).

-- name: UpsertMCPBoundApproval :one
INSERT INTO mcp_bound_publication_approval (
    payload_digest, origin, approved_by, approved_at, target_system, recipient_ref,
    text_sha256, result_ref, result_revision, permission_digest, tool_schema_sha256
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (payload_digest) DO UPDATE SET payload_digest = EXCLUDED.payload_digest
RETURNING payload_digest, origin, approved_by, approved_at, target_system, recipient_ref,
          text_sha256, result_ref, result_revision, permission_digest, tool_schema_sha256,
          (revoked_at IS NOT NULL)::boolean AS revoked;

-- name: RevokeMCPBoundApproval :execrows
UPDATE mcp_bound_publication_approval
SET revoked_at = COALESCE(revoked_at, clock_timestamp())
WHERE payload_digest = $1;

-- name: LockMCPBoundApproval :one
SELECT payload_digest, origin, approved_by, approved_at, target_system, recipient_ref,
       text_sha256, result_ref, result_revision, permission_digest, tool_schema_sha256,
       (revoked_at IS NOT NULL)::boolean AS revoked
FROM mcp_bound_publication_approval
WHERE payload_digest = $1
FOR UPDATE;

-- name: ReserveMCPOutboundAction :one
INSERT INTO mcp_outbound_action (payload_digest, status, attempts, updated_at)
VALUES ($1, 'unknown', 1, clock_timestamp())
ON CONFLICT (payload_digest) DO UPDATE
    SET status = 'unknown',
        attempts = mcp_outbound_action.attempts + 1,
        updated_at = clock_timestamp()
    WHERE mcp_outbound_action.status = 'failed'
RETURNING payload_digest, status, attempts, COALESCE(external_message_id, '')::text AS external_message_id, updated_at;

-- name: GetMCPOutboundAction :one
SELECT payload_digest, status, attempts, COALESCE(external_message_id, '')::text AS external_message_id, updated_at
FROM mcp_outbound_action
WHERE payload_digest = $1;

-- name: LockMCPOutboundAction :one
SELECT payload_digest, status, attempts, COALESCE(external_message_id, '')::text AS external_message_id, updated_at
FROM mcp_outbound_action
WHERE payload_digest = $1
FOR UPDATE;

-- name: FinishMCPOutboundAction :one
UPDATE mcp_outbound_action
SET status = sqlc.arg(status),
    external_message_id = NULLIF(sqlc.arg(external_message_id)::text, ''),
    updated_at = clock_timestamp()
WHERE payload_digest = sqlc.arg(payload_digest)
  AND status = 'unknown'
  AND attempts = sqlc.arg(attempts)
RETURNING payload_digest, status, attempts, COALESCE(external_message_id, '')::text AS external_message_id, updated_at;

-- name: LockMCPOutboundActionNoWait :one
SELECT payload_digest
FROM mcp_outbound_action
WHERE payload_digest = $1
FOR UPDATE NOWAIT;

-- name: IsMCPOutboundEcho :one
SELECT EXISTS (
    SELECT 1 FROM mcp_bound_publication_approval a
    JOIN mcp_outbound_action o USING (payload_digest)
    WHERE a.target_system = sqlc.arg(target_system)
      AND a.recipient_ref = sqlc.arg(recipient_ref)
      AND o.status IN ('unknown', 'delivered')
      AND ((sqlc.arg(external_message_id)::text <> '' AND o.external_message_id = sqlc.arg(external_message_id)::text)
           OR (sqlc.arg(match_text)::boolean AND a.text_sha256 = sqlc.arg(text_sha256)))
)::boolean AS is_echo;

-- name: EnsureMCPPublicationChannel :one
INSERT INTO mcp_publication_channel (project_id, audience_id, connection_id)
VALUES ($1, $2, $3)
ON CONFLICT (project_id, audience_id, connection_id)
DO UPDATE SET connection_id = EXCLUDED.connection_id
RETURNING id;

-- name: GetMCPPublicationChannelScope :one
SELECT project_id, audience_id
FROM mcp_publication_channel
WHERE id = $1;

-- name: GetLatestMCPPublishedRevision :one
SELECT r.channel_id, r.revision
FROM mcp_publication_channel c
JOIN published_result_revision r ON r.channel_id = c.id
WHERE c.project_id = $1 AND c.audience_id = $2 AND r.result_ref = $3
ORDER BY r.revision DESC
LIMIT 1;

-- name: IsMCPPublishedProjectionIdentical :one
SELECT (projection = sqlc.arg(projection)::jsonb)::boolean AS identical
FROM published_result_revision
WHERE channel_id = sqlc.arg(channel_id)
  AND result_ref = sqlc.arg(result_ref)
  AND revision = sqlc.arg(revision);

-- name: InsertMCPPublishedResultRevision :exec
INSERT INTO published_result_revision (channel_id, projection)
VALUES ($1, $2);

-- name: GetMCPPublishedResults :many
SELECT c.connection_id,
       selected.projection,
       latest_stale.stale_at
FROM mcp_publication_channel c
JOIN published_result_revision latest ON latest.channel_id = c.id
JOIN published_result_revision selected ON selected.channel_id = c.id
    AND selected.result_ref = latest.result_ref
    AND selected.revision = COALESCE(NULLIF(sqlc.arg(revision)::bigint, 0), latest.revision)
CROSS JOIN LATERAL (
    SELECT COALESCE(bool_or(head.op = 'withdraw'), false) AS withdrawn
    FROM signal_basis_link b
    JOIN external_signal_revision head
      ON (head.project_id, head.connection_id, head.item) = (b.project_id, b.connection_id, b.item)
     AND head.valid_to IS NULL
    WHERE b.project_id = sqlc.arg(project_id)
      AND b.dependent_kind = 'published_result_revision'
      AND b.dependent_id = latest.sequence::text
) basis
CROSS JOIN LATERAL (
    SELECT COALESCE(bool_or(head.op = 'withdraw'), false) AS withdrawn
    FROM signal_basis_link b
    JOIN external_signal_revision head
      ON (head.project_id, head.connection_id, head.item) = (b.project_id, b.connection_id, b.item)
     AND head.valid_to IS NULL
    WHERE b.project_id = sqlc.arg(project_id)
      AND b.dependent_kind = 'published_result_revision'
      AND b.dependent_id = selected.sequence::text
) selected_basis
LEFT JOIN LATERAL (
    SELECT b.stale_at
    FROM signal_basis_link b
    JOIN external_signal_revision head
      ON (head.project_id, head.connection_id, head.item) = (b.project_id, b.connection_id, b.item)
     AND head.valid_to IS NULL
    WHERE selected.sequence = latest.sequence
      AND b.project_id = sqlc.arg(project_id)
      AND b.dependent_kind = 'published_result_revision'
      AND b.dependent_id = latest.sequence::text
      AND b.status = 'stale_input'
      AND b.stale_at IS NOT NULL
    ORDER BY b.stale_at DESC
    LIMIT 1
) latest_stale ON true
WHERE c.project_id = sqlc.arg(project_id)
  AND c.audience_id = sqlc.arg(audience_id)
  AND ((sqlc.arg(connection_id)::text = '' AND sqlc.arg(external_key)::text = '') OR c.connection_id = sqlc.arg(connection_id)::text)
  AND (sqlc.arg(result_ref)::text = '' OR latest.result_ref = sqlc.arg(result_ref)::text)
  AND (sqlc.arg(external_key)::text = '' OR latest.external_key = sqlc.arg(external_key)::text)
  AND (sqlc.arg(channel_id)::text = '' OR c.id = sqlc.arg(channel_id)::text)
  AND NOT latest.withdrawn AND NOT basis.withdrawn AND NOT selected_basis.withdrawn
  AND (NOT sqlc.arg(require_human_acceptance)::boolean OR latest.acceptance_origin = 'human_direct')
  AND NOT EXISTS (
      SELECT 1 FROM published_result_revision newer
      WHERE newer.channel_id = latest.channel_id
        AND newer.result_ref = latest.result_ref
        AND newer.revision > latest.revision
  )
LIMIT 2;

-- name: GetMCPChangesHeadSequence :one
SELECT COALESCE(max(r.sequence), 0)::bigint AS head_sequence
FROM mcp_publication_channel c
JOIN published_result_revision r ON r.channel_id = c.id
WHERE c.project_id = sqlc.arg(project_id)
  AND c.audience_id = sqlc.arg(audience_id)
  AND (sqlc.arg(connection_id)::text = '' OR c.connection_id = sqlc.arg(connection_id)::text);

-- name: ListMCPChangesDelta :many
SELECT r.sequence, r.withdrawn, r.projection, stale.stale_at
FROM mcp_publication_channel c
JOIN published_result_revision r ON r.channel_id = c.id
CROSS JOIN LATERAL (
    SELECT COALESCE(bool_or(head.op = 'withdraw'), false) AS withdrawn
    FROM signal_basis_link b
    JOIN external_signal_revision head
      ON (head.project_id, head.connection_id, head.item) = (b.project_id, b.connection_id, b.item)
     AND head.valid_to IS NULL
    WHERE b.project_id = sqlc.arg(project_id)
      AND b.dependent_kind = 'published_result_revision'
      AND b.dependent_id = r.sequence::text
) basis
LEFT JOIN LATERAL (
    SELECT b.stale_at
    FROM signal_basis_link b
    JOIN external_signal_revision head
      ON (head.project_id, head.connection_id, head.item) = (b.project_id, b.connection_id, b.item)
     AND head.valid_to IS NULL
    WHERE b.project_id = sqlc.arg(project_id)
      AND b.dependent_kind = 'published_result_revision'
      AND b.dependent_id = r.sequence::text
      AND b.status = 'stale_input'
      AND b.stale_at IS NOT NULL
    ORDER BY b.stale_at DESC
    LIMIT 1
) stale ON true
WHERE c.project_id = sqlc.arg(project_id)
  AND c.audience_id = sqlc.arg(audience_id)
  AND (sqlc.arg(connection_id)::text = '' OR c.connection_id = sqlc.arg(connection_id)::text)
  AND r.sequence <= sqlc.arg(head_sequence)::bigint
  AND r.sequence > sqlc.arg(after_sequence)::bigint
  AND (NOT sqlc.arg(require_human_acceptance)::boolean OR r.acceptance_origin = 'human_direct')
  AND NOT basis.withdrawn
ORDER BY r.sequence
LIMIT sqlc.arg(page_limit);

-- name: ListMCPChangesSnapshot :many
SELECT r.sequence, r.withdrawn, r.projection, stale.stale_at
FROM (
    SELECT DISTINCT ON (r.result_ref COLLATE "C")
        r.result_ref, r.sequence, r.withdrawn, r.acceptance_origin, r.projection
    FROM mcp_publication_channel c
    JOIN published_result_revision r ON r.channel_id = c.id
    WHERE c.project_id = sqlc.arg(project_id)
      AND c.audience_id = sqlc.arg(audience_id)
      AND (sqlc.arg(connection_id)::text = '' OR c.connection_id = sqlc.arg(connection_id)::text)
      AND r.sequence <= sqlc.arg(head_sequence)::bigint
      AND r.result_ref COLLATE "C" > sqlc.arg(after_result_ref)::text
    ORDER BY r.result_ref COLLATE "C", r.sequence DESC
) r
CROSS JOIN LATERAL (
    SELECT COALESCE(bool_or(head.op = 'withdraw'), false) AS withdrawn
    FROM signal_basis_link b
    JOIN external_signal_revision head
      ON (head.project_id, head.connection_id, head.item) = (b.project_id, b.connection_id, b.item)
     AND head.valid_to IS NULL
    WHERE b.project_id = sqlc.arg(project_id)
      AND b.dependent_kind = 'published_result_revision'
      AND b.dependent_id = r.sequence::text
) basis
LEFT JOIN LATERAL (
    SELECT b.stale_at
    FROM signal_basis_link b
    JOIN external_signal_revision head
      ON (head.project_id, head.connection_id, head.item) = (b.project_id, b.connection_id, b.item)
     AND head.valid_to IS NULL
    WHERE b.project_id = sqlc.arg(project_id)
      AND b.dependent_kind = 'published_result_revision'
      AND b.dependent_id = r.sequence::text
      AND b.status = 'stale_input'
      AND b.stale_at IS NOT NULL
    ORDER BY b.stale_at DESC
    LIMIT 1
) stale ON true
WHERE NOT r.withdrawn AND NOT basis.withdrawn
  AND (NOT sqlc.arg(require_human_acceptance)::boolean OR r.acceptance_origin = 'human_direct')
ORDER BY r.result_ref COLLATE "C"
LIMIT sqlc.arg(page_limit);

-- name: GetMCPConsumerCursor :one
SELECT permission_fingerprint, sequence, snapshot_after
FROM mcp_consumer_cursor
WHERE token = $1 AND consumer_id = $2 AND expires_at > now();

-- name: DeleteExpiredMCPConsumerCursors :exec
DELETE FROM mcp_consumer_cursor
WHERE consumer_id = $1 AND expires_at <= now();

-- name: UpsertMCPConsumerCursor :one
INSERT INTO mcp_consumer_cursor (consumer_id, permission_fingerprint, sequence, snapshot_after, expires_at)
VALUES ($1, $2, $3, $4, now() + interval '7 days')
ON CONFLICT (consumer_id, permission_fingerprint, sequence, snapshot_after) DO UPDATE
SET expires_at = EXCLUDED.expires_at,
    token = CASE WHEN mcp_consumer_cursor.expires_at > now()
        THEN mcp_consumer_cursor.token ELSE EXCLUDED.token END
RETURNING token::text AS token;

-- name: HasMCPPublicationChannel :one
SELECT EXISTS (
    SELECT FROM mcp_publication_channel
    WHERE id = $1 AND project_id = $2 AND audience_id = $3 AND connection_id = $4
)::boolean AS exists;

-- name: GetLatestMCPPublicationProjection :one
SELECT r.projection
FROM published_result_revision r
JOIN mcp_publication_channel c ON c.id = r.channel_id
WHERE c.project_id = sqlc.arg(project_id)
  AND c.audience_id = sqlc.arg(audience_id)
  AND r.result_ref = sqlc.arg(result_ref)
  AND (sqlc.arg(connection_id)::text = '' OR c.connection_id = sqlc.arg(connection_id)::text)
ORDER BY r.revision DESC
LIMIT 1;
