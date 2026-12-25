-- Queries for SharedContext domain (R2: knowledge/shared_context_pg.go).

-- name: RecallPinnedSharedContextBriefs :many
SELECT project_id, scope, source_uri, source_revision, content_sha256, provenance, derived_from,
       actor_id, run_id, valid_from, valid_to, recorded_at, status, revision, body, superseded_at, invalidated_at
FROM shared_context_brief
WHERE project_id = sqlc.arg(project_id)
  AND scope IN ('global', sqlc.arg(scope)::text)
  AND status = 'active'
  AND valid_from <= transaction_timestamp()
  AND valid_to IS NULL
  AND superseded_at IS NULL
  AND invalidated_at IS NULL
  AND (provenance->>'confidentiality' = 'public'
       OR (sqlc.arg(allow_private)::boolean AND provenance->>'confidentiality' = 'private'))
  AND provenance->>'trust_level' IN ('trusted_local', 'endorsed')
ORDER BY (scope <> 'global'), scope;

-- name: RecallPinnedSharedContextBriefSnapshot :many
SELECT project_id, scope, source_uri, source_revision, content_sha256, provenance, derived_from,
       actor_id, run_id, valid_from, valid_to, recorded_at, status, revision,
       (CASE WHEN status = 'active' THEN body ELSE '' END)::text AS body,
       superseded_at, invalidated_at
FROM (SELECT 'global'::text UNION SELECT sqlc.arg(scope)::text) AS scopes(role)
CROSS JOIN LATERAL (
    SELECT * FROM shared_context_brief
    WHERE project_id = sqlc.arg(project_id) AND scope = scopes.role
    ORDER BY revision DESC LIMIT 1
) head
WHERE valid_from <= statement_timestamp()
  AND valid_to IS NULL
  AND superseded_at IS NULL
  AND (status = 'stale_input' OR (status = 'active' AND invalidated_at IS NULL))
  AND (provenance->>'confidentiality' = 'public'
       OR (sqlc.arg(allow_private)::boolean AND provenance->>'confidentiality' = 'private'))
ORDER BY (scope <> 'global'), scope;

-- name: ListSharedContextEntriesPage :many
SELECT project_id, scope, source_uri, source_revision, content_sha256, provenance, derived_from,
       actor_id, run_id, valid_from, valid_to, recorded_at, status, kind, body, id
FROM shared_context_entry
WHERE project_id = sqlc.arg(project_id)
  AND scope IN ('global', sqlc.arg(scope)::text)
  AND status = 'active'
  AND valid_from <= transaction_timestamp()
  AND valid_to IS NULL
  AND superseded_at IS NULL
  AND invalidated_at IS NULL
  AND (provenance->>'confidentiality' = 'public'
       OR (sqlc.arg(allow_private)::boolean AND provenance->>'confidentiality' = 'private'))
  AND ((kind IN ('episode', 'observation') AND provenance->>'trust_level' IN ('trusted_local', 'endorsed'))
       OR (sqlc.arg(include_untrusted)::boolean AND kind = 'untrusted_observations' AND provenance->>'trust_level' = 'untrusted_external'))
  AND (sqlc.narg(after_id)::bigint IS NULL OR (recorded_at, id) < (sqlc.narg(after_recorded_at)::timestamptz, sqlc.narg(after_id)::bigint))
ORDER BY recorded_at DESC, id DESC
LIMIT sqlc.arg(page_limit);

-- name: ListClosedSignalResultIndices :many
SELECT DISTINCT r.result_index::integer AS result_index
FROM jsonb_to_recordset(sqlc.arg(refs)::jsonb) AS r(result_index int, connection_id text, item text, revision text)
JOIN external_signal_revision s
  ON (s.project_id, s.connection_id, s.item, s.revision) = (sqlc.arg(project_id), r.connection_id, r.item, r.revision)
WHERE s.superseded_at IS NOT NULL OR s.invalidated_at IS NOT NULL;

-- name: GetLatestSharedContextBrief :one
SELECT revision, source_uri, source_revision, content_sha256
FROM shared_context_brief
WHERE project_id = $1 AND scope = $2
ORDER BY revision DESC
LIMIT 1;

-- name: SupersedeSharedContextBrief :exec
UPDATE shared_context_brief
SET status = 'superseded',
    superseded_at = $4
WHERE project_id = $1 AND scope = $2 AND revision = $3 AND status = 'active';

-- name: InsertSharedContextBrief :exec
INSERT INTO shared_context_brief (
    project_id, scope, source_uri, source_revision, content_sha256, provenance, derived_from,
    actor_id, run_id, valid_from, valid_to, recorded_at, revision, body
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14);

-- name: InsertSharedContextEntry :exec
INSERT INTO shared_context_entry (
    project_id, scope, source_uri, source_revision, content_sha256, provenance, derived_from,
    actor_id, run_id, valid_from, valid_to, recorded_at, kind, body
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14);

-- name: HasClosedSharedContextSources :one
WITH anchors AS (
    SELECT * FROM jsonb_to_recordset(sqlc.arg(anchors)::jsonb)
        AS a(source_uri text, revision text, content_sha256 text)
)
SELECT EXISTS (
    SELECT FROM anchors a
    WHERE EXISTS (
        SELECT FROM shared_context_invalidation i
        WHERE (i.project_id, i.source_uri, i.source_revision) = (sqlc.arg(project_id), a.source_uri, a.revision)
    ) OR (
        SELECT bool_and(status <> 'active') FROM (
            SELECT status FROM shared_context_brief
            WHERE (project_id, source_uri, source_revision, content_sha256) =
                  (sqlc.arg(project_id), a.source_uri, a.revision, a.content_sha256)
            UNION ALL
            SELECT status FROM shared_context_entry
            WHERE (project_id, source_uri, source_revision, content_sha256) =
                  (sqlc.arg(project_id), a.source_uri, a.revision, a.content_sha256)
        ) versions
    )
)::boolean AS closed;

-- name: InsertSharedContextInvalidation :execrows
INSERT INTO shared_context_invalidation (
    project_id, source_uri, source_revision, reason, actor_id, invalidated_at
) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING;

-- name: LockSharedContextProject :exec
SELECT pg_advisory_xact_lock(hashtextextended('shared-context:' || sqlc.arg(project_id)::text, 0));

-- name: CascadeSharedContextInvalidation :exec
WITH RECURSIVE affected(source_uri, revision, content_sha256, needle) AS (
    SELECT sqlc.arg(source_uri)::text, sqlc.arg(source_revision)::text, sqlc.narg(content_sha256)::text,
           jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
               'source_uri', sqlc.arg(source_uri)::text, 'revision', sqlc.arg(source_revision)::text, 'content_sha256', sqlc.narg(content_sha256)::text)))
    UNION
    SELECT d.source_uri, d.source_revision, d.content_sha256,
           jsonb_build_array(jsonb_build_object(
               'source_uri', d.source_uri, 'revision', d.source_revision, 'content_sha256', d.content_sha256))
    FROM affected a
    CROSS JOIN LATERAL (
        SELECT b.source_uri, b.source_revision, b.content_sha256 FROM shared_context_brief b
        WHERE b.project_id = sqlc.arg(project_id) AND b.status = 'active' AND b.derived_from @> a.needle
        UNION ALL
        SELECT e.source_uri, e.source_revision, e.content_sha256 FROM shared_context_entry e
        WHERE e.project_id = sqlc.arg(project_id) AND e.status = 'active' AND e.derived_from @> a.needle
    ) d
), closed_briefs AS (
    UPDATE shared_context_brief b
    SET status = CASE WHEN b.source_uri = sqlc.arg(source_uri)::text AND b.source_revision = sqlc.arg(source_revision)::text
                           AND (sqlc.narg(content_sha256)::text IS NULL OR b.content_sha256 = sqlc.narg(content_sha256)::text) THEN 'invalidated' ELSE 'stale_input' END,
        invalidated_at = sqlc.arg(invalidated_at)::timestamptz
    WHERE b.project_id = sqlc.arg(project_id) AND b.status = 'active' AND EXISTS (
        SELECT FROM affected a WHERE (a.source_uri, a.revision) = (b.source_uri, b.source_revision)
            AND (a.content_sha256 IS NULL OR a.content_sha256 = b.content_sha256)
    )
)
UPDATE shared_context_entry e
SET status = CASE WHEN e.source_uri = sqlc.arg(source_uri)::text AND e.source_revision = sqlc.arg(source_revision)::text
                       AND (sqlc.narg(content_sha256)::text IS NULL OR e.content_sha256 = sqlc.narg(content_sha256)::text) THEN 'invalidated' ELSE 'stale_input' END,
    invalidated_at = sqlc.arg(invalidated_at)::timestamptz
WHERE e.project_id = sqlc.arg(project_id) AND e.status = 'active' AND EXISTS (
    SELECT FROM affected a WHERE (a.source_uri, a.revision) = (e.source_uri, e.source_revision)
        AND (a.content_sha256 IS NULL OR a.content_sha256 = e.content_sha256)
);
