-- name: ClaimGetOriginMessageProvenance :one
SELECT integrity, confidentiality
FROM message_provenance
WHERE message_id = $1;

-- name: ClaimInsert :one
INSERT INTO claim (
    statement, origin_message_id, source_locator, scope, topic_key, integrity, confidentiality
) VALUES (
    $1, $2, $3, $4, $5, $6, $7
)
RETURNING id, statement, origin_message_id, source_locator, scope, topic_key, integrity, confidentiality, created_at;

-- name: ClaimGetConfidentiality :one
SELECT confidentiality
FROM claim
WHERE id = $1;

-- name: ClaimGetEvidenceTarget :one
SELECT claim_id, integrity
FROM claim_evidence
WHERE id = $1;

-- name: ClaimInsertEvidence :one
INSERT INTO claim_evidence (
    claim_id, kind, relation, source_ref, actor_id,
    integrity, confidentiality, input_digest, valid_from, valid_until, supersedes_id
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, $10, $11
)
RETURNING id, claim_id, kind, relation, source_ref, actor_id,
          integrity, confidentiality, input_digest, valid_from, valid_until, recorded_at, supersedes_id;

-- name: ClaimGetOriginAndConfidentiality :one
SELECT origin_message_id, confidentiality
FROM claim
WHERE id = $1;

-- name: ClaimList :many
SELECT id, statement, origin_message_id, source_locator, scope, topic_key,
       integrity, confidentiality, created_at
FROM claim
WHERE (NOT sqlc.arg(exclude_private)::boolean OR confidentiality <> 'private')
  AND (sqlc.arg(origin_message_id)::bigint = 0 OR origin_message_id = sqlc.arg(origin_message_id)::bigint)
  AND (sqlc.arg(topic_key)::text = '' OR topic_key = sqlc.arg(topic_key)::text)
ORDER BY created_at DESC, id ASC;

-- name: ClaimListEvidenceByClaimIDs :many
SELECT id, claim_id, kind, relation, source_ref, actor_id,
       integrity, confidentiality, input_digest, valid_from, valid_until,
       recorded_at, supersedes_id
FROM claim_evidence
WHERE claim_id::text = ANY(sqlc.arg(claim_ids)::text[])
  AND (NOT sqlc.arg(exclude_private)::boolean OR confidentiality <> 'private')
ORDER BY recorded_at ASC, id ASC;
