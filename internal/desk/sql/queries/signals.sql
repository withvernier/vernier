-- Queries for Signals domain (R2: api_signals.go, signal_v1_store.go, signal_pipeline.go, signal_river_worker.go).

-- name: GetClockTimestamp :one
SELECT clock_timestamp()::timestamptz AS now;

-- name: ListDeskSignalRevisions :many
SELECT s.connection_id,
       s.envelope,
       s.delivered_by,
       s.integrity,
       s.confidentiality,
       s.content_sha256,
       s.valid_from,
       s.recorded_at,
       s.valid_to,
       s.superseded_at,
       s.invalidated_at,
       EXISTS (
           SELECT 1 FROM signal_basis_link b
           WHERE b.project_id = s.project_id
             AND b.connection_id = s.connection_id
             AND b.item = s.item
             AND b.status = 'stale_input'
             AND (sqlc.arg(item)::text = '' OR b.revision = s.revision)
       )::boolean AS stale_input
FROM external_signal_revision s
WHERE s.project_id = sqlc.arg(project_id)
  AND (sqlc.arg(connection_id)::text = '' OR s.connection_id = sqlc.arg(connection_id)::text)
  AND ((sqlc.arg(item)::text = '' AND s.valid_to IS NULL) OR s.item = sqlc.arg(item)::text)
ORDER BY s.connection_id, s.item, s.sequence;

-- name: UpsertExternalConnection :exec
INSERT INTO external_connection (project_id, connection_id, state, mode, confidentiality, origin_host)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (project_id, connection_id) DO UPDATE SET
    state = EXCLUDED.state,
    mode = EXCLUDED.mode,
    confidentiality = EXCLUDED.confidentiality,
    origin_host = EXCLUDED.origin_host;

-- name: GetExternalConnection :one
SELECT state, mode, confidentiality, origin_host
FROM external_connection
WHERE project_id = $1 AND connection_id = $2;

-- name: LockExternalConnection :one
SELECT state, mode, confidentiality, origin_host
FROM external_connection
WHERE project_id = $1 AND connection_id = $2
FOR UPDATE;

-- name: GetSignalV1ItemHead :one
SELECT head.envelope,
       head.confidentiality,
       COALESCE(first.envelope->>'thread', '')::text AS thread
FROM external_signal_revision AS head
JOIN external_signal_revision AS first USING (project_id, connection_id, item)
WHERE head.project_id = $1
  AND head.connection_id = $2
  AND head.item = $3
  AND head.valid_to IS NULL
  AND first.replaces IS NULL;

-- name: GetSignalV1RevisionEnvelope :one
SELECT envelope
FROM external_signal_revision
WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4;

-- name: InsertExternalSignalRevision :exec
INSERT INTO external_signal_revision (
    project_id, connection_id, item, revision, replaces, op, envelope, content_sha256,
    delivered_by, integrity, confidentiality, valid_from, recorded_at
) VALUES (
    sqlc.arg(project_id),
    sqlc.arg(connection_id),
    sqlc.arg(item),
    sqlc.arg(revision),
    NULLIF(sqlc.arg(replaces)::text, ''),
    sqlc.arg(op),
    sqlc.arg(envelope),
    sqlc.arg(content_sha256),
    sqlc.arg(delivered_by),
    sqlc.arg(integrity),
    sqlc.arg(confidentiality),
    sqlc.arg(recorded_at)::timestamptz,
    sqlc.arg(recorded_at)::timestamptz
);

-- name: CloseExternalSignalRevision :exec
UPDATE external_signal_revision
SET valid_to = sqlc.arg(closed_at)::timestamptz,
    superseded_at = CASE WHEN sqlc.arg(op)::text = 'observe' THEN sqlc.arg(closed_at)::timestamptz END,
    invalidated_at = CASE WHEN sqlc.arg(op)::text = 'withdraw' THEN sqlc.arg(closed_at)::timestamptz END
WHERE project_id = sqlc.arg(project_id)
  AND connection_id = sqlc.arg(connection_id)
  AND item = sqlc.arg(item)
  AND revision = sqlc.arg(revision);

-- name: MarkSignalBasisLinksStale :exec
UPDATE signal_basis_link
SET status = 'stale_input',
    stale_at = $5
WHERE project_id = $1
  AND connection_id = $2
  AND item = $3
  AND revision = $4
  AND status = 'active';

-- name: GetExternalSignalRevision :one
SELECT envelope, delivered_by, integrity, confidentiality, content_sha256,
       valid_from, recorded_at, valid_to, superseded_at, invalidated_at
FROM external_signal_revision
WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4;

-- name: ListActiveExternalSignals :many
SELECT envelope, delivered_by, integrity, confidentiality, content_sha256,
       valid_from, recorded_at, valid_to, superseded_at, invalidated_at
FROM external_signal_revision
WHERE project_id = $1 AND connection_id = $2 AND valid_to IS NULL
ORDER BY item;

-- name: ListExternalSignalRevisions :many
SELECT envelope, delivered_by, integrity, confidentiality, content_sha256,
       valid_from, recorded_at, valid_to, superseded_at, invalidated_at
FROM external_signal_revision
WHERE project_id = $1 AND connection_id = $2 AND item = $3
ORDER BY sequence;

-- name: GetObservedSignalValidTo :one
SELECT valid_to
FROM external_signal_revision
WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4 AND op = 'observe';

-- name: InsertSignalBasisLink :exec
INSERT INTO signal_basis_link (
    project_id, connection_id, item, revision, dependent_kind, dependent_id, status, stale_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT DO NOTHING;

-- name: ListSignalBasisLinks :many
SELECT dependent_kind, dependent_id, status, stale_at
FROM signal_basis_link
WHERE project_id = $1 AND connection_id = $2 AND item = $3 AND revision = $4
ORDER BY dependent_kind, dependent_id;

-- name: RecordSignalDecisionOrigin :execrows
INSERT INTO decision_origin (request_id, origin)
VALUES ($1, $2)
ON CONFLICT (request_id) DO NOTHING;

-- name: GetSignalDecisionOrigin :one
SELECT origin
FROM decision_origin
WHERE request_id = $1;

-- name: GetApprovedSignalDecision :one
SELECT o.origin, r.task_id::text AS task_id
FROM decision d
JOIN decision_origin o USING (request_id)
JOIN review_request r ON r.id = d.request_id
JOIN submission s ON s.request_id = r.id
WHERE d.request_id = $1
  AND d.verdict = 'approve'
  AND r.part IS NOT NULL
  AND s.body ~ '[^[:space:]]';

-- name: GetSignalPublicationChannelAudience :one
SELECT audience_id
FROM mcp_publication_channel
WHERE id = $1 AND project_id = $2 AND connection_id IN ('', $3);

-- name: GetTaskSignalBasisStatus :one
SELECT status
FROM signal_basis_link
WHERE (project_id, connection_id, item, revision) = ($1, $2, $3, $4)
  AND dependent_kind = 'task'
  AND dependent_id = $5;

-- name: IsSignalPublicationIdentical :one
SELECT (
    r.channel_id = sqlc.arg(channel_id)
    AND r.projection = sqlc.arg(projection)::jsonb
    AND EXISTS (
        SELECT FROM signal_basis_link b
        WHERE (b.project_id, b.connection_id, b.item, b.revision, b.dependent_kind, b.dependent_id)
            = (sqlc.arg(project_id), sqlc.arg(connection_id), sqlc.arg(item), sqlc.arg(signal_revision), sqlc.arg(dependent_kind), r.sequence::text)
    )
)::boolean AS identical
FROM published_result_revision r
JOIN mcp_publication_channel c ON c.id = r.channel_id
WHERE c.project_id = sqlc.arg(project_id)
  AND c.audience_id = sqlc.arg(audience_id)
  AND r.result_ref = sqlc.arg(result_ref)
  AND r.revision = sqlc.arg(result_revision);

-- name: HasSignalPublicationConflict :one
SELECT EXISTS (
    SELECT FROM published_result_revision r
    JOIN mcp_publication_channel c ON c.id = r.channel_id
    WHERE c.project_id = $1
      AND c.audience_id = $2
      AND r.result_ref = $3
      AND (r.channel_id <> $4 OR r.revision >= $5)
)::boolean AS conflict;

-- name: RecordSignalPropagationError :exec
UPDATE signal_propagation_outbox
SET attempts = attempts + 1,
    last_error = sqlc.arg(last_error)::text
WHERE id = sqlc.arg(id) AND status = 'pending';

-- name: LockSignalPropagationOutbox :one
SELECT status
FROM signal_propagation_outbox
WHERE id = $1
FOR UPDATE;

-- name: MarkSignalPropagationProcessed :exec
UPDATE signal_propagation_outbox
SET status = 'processed',
    attempts = attempts + 1,
    last_error = NULL,
    processed_at = clock_timestamp()
WHERE id = $1;

-- name: ListStaleSignalPublications :many
SELECT r.sequence, r.channel_id, c.audience_id, r.projection
FROM signal_basis_link b
JOIN published_result_revision r ON r.sequence =
    CASE WHEN b.dependent_kind = sqlc.arg(dependent_kind)::text THEN b.dependent_id::bigint END
JOIN mcp_publication_channel c ON c.id = r.channel_id AND c.project_id = b.project_id
WHERE (b.project_id, b.connection_id, b.item, b.revision) = (sqlc.arg(project_id), sqlc.arg(connection_id), sqlc.arg(item), sqlc.arg(revision))
  AND b.dependent_kind = sqlc.arg(dependent_kind)::text
  AND b.status = 'stale_input'
ORDER BY c.audience_id COLLATE "C", r.sequence;

-- name: GetLatestPublishedResultSequence :one
SELECT sequence
FROM published_result_revision
WHERE channel_id = $1 AND result_ref = $2
ORDER BY revision DESC
LIMIT 1;

-- name: LockSignalConnectionID :one
SELECT connection_id
FROM external_connection
WHERE project_id = $1 AND connection_id = $2
FOR UPDATE;

-- name: LockMCPPublicationAudience :exec
SELECT pg_advisory_xact_lock(hashtextextended(
    jsonb_build_array('vernier.mcp.publication', sqlc.arg(project_id)::text, sqlc.arg(audience_id)::text)::text, 0
));

-- name: InsertSignalBasisLinkFromObserved :execrows
INSERT INTO signal_basis_link (
    project_id, connection_id, item, revision, dependent_kind, dependent_id, status, stale_at
)
SELECT e.project_id,
       e.connection_id,
       e.item,
       e.revision,
       sqlc.arg(dependent_kind)::text,
       sqlc.arg(dependent_id)::text,
       CASE WHEN e.valid_to IS NULL THEN 'active' ELSE 'stale_input' END,
       e.valid_to
FROM external_signal_revision e
WHERE (e.project_id, e.connection_id, e.item, e.revision) = (sqlc.arg(project_id), sqlc.arg(connection_id), sqlc.arg(item), sqlc.arg(revision))
  AND e.op = 'observe';

-- name: InsertPublishedResultRevisionReturningSeq :one
INSERT INTO published_result_revision (channel_id, projection)
VALUES ($1, $2)
RETURNING sequence;

-- name: GetPendingSignalPropagationEvent :one
SELECT o.id,
       o.project_id,
       o.connection_id,
       o.external_object_id,
       o.revision,
       COALESCE(r.replaces, '')::text AS replaces,
       o.event_kind,
       r.recorded_at,
       (NOT EXISTS (
           SELECT FROM signal_propagation_outbox prior
           WHERE (prior.project_id, prior.connection_id, prior.external_object_id)
               = (o.project_id, o.connection_id, o.external_object_id)
             AND prior.status = 'pending'
             AND prior.revision_num < o.revision_num
       ))::boolean AS ready
FROM signal_propagation_outbox o
JOIN external_signal_revision r ON (r.project_id, r.connection_id, r.item, r.revision)
    = (o.project_id, o.connection_id, o.external_object_id, o.revision)
WHERE o.project_id = $1 AND o.id = $2 AND o.status = 'pending';

-- name: ListReadySignalPropagationOutbox :many
SELECT o.project_id, o.id, o.revision_num
FROM signal_propagation_outbox o
WHERE o.status = 'pending'
  AND o.revision_num > $1
  AND NOT EXISTS (
      SELECT FROM signal_propagation_outbox prior
      WHERE (prior.project_id, prior.connection_id, prior.external_object_id)
          = (o.project_id, o.connection_id, o.external_object_id)
        AND prior.status = 'pending'
        AND prior.revision_num < o.revision_num
  )
ORDER BY o.revision_num
LIMIT $2;
