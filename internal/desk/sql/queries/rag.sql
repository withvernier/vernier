-- Queries for internal/desk/rag.go (VRN-444 Local RAG Knowledge Store)

-- name: RagListSources :many
SELECT s.source_key, s.title, s.root_path, s.authority, s.trust, s.include_globs, s.last_indexed_at,
       COALESCE(d.doc_count, 0)::bigint AS doc_count,
       COALESCE(c.chunk_count, 0)::bigint AS chunk_count,
       COALESCE(c.embedded_count, 0)::bigint AS embedded_count
FROM rag_sources s
LEFT JOIN (
    SELECT source_key, count(*)::bigint AS doc_count
    FROM rag_documents GROUP BY source_key
) d ON d.source_key = s.source_key
LEFT JOIN (
    SELECT source_key, count(*)::bigint AS chunk_count, count(embedding)::bigint AS embedded_count
    FROM rag_chunks GROUP BY source_key
) c ON c.source_key = s.source_key
ORDER BY s.authority ASC, s.source_key ASC;

-- name: RagGetSource :one
SELECT s.source_key, s.title, s.root_path, s.authority, s.trust, s.include_globs, s.last_indexed_at,
       COALESCE(d.doc_count, 0)::bigint AS doc_count,
       COALESCE(c.chunk_count, 0)::bigint AS chunk_count,
       COALESCE(c.embedded_count, 0)::bigint AS embedded_count
FROM rag_sources s
LEFT JOIN (
    SELECT rd.source_key, count(*)::bigint AS doc_count
    FROM rag_documents rd WHERE rd.source_key = $1 GROUP BY rd.source_key
) d ON d.source_key = s.source_key
LEFT JOIN (
    SELECT rc.source_key, count(*)::bigint AS chunk_count, count(rc.embedding)::bigint AS embedded_count
    FROM rag_chunks rc WHERE rc.source_key = $1 GROUP BY rc.source_key
) c ON c.source_key = s.source_key
WHERE s.source_key = $1;

-- name: RagUpsertSource :one
INSERT INTO rag_sources (source_key, title, root_path, authority, trust, include_globs, updated_at)
VALUES (
    sqlc.arg(source_key)::text, sqlc.arg(title)::text, sqlc.arg(root_path)::text,
    sqlc.arg(authority)::smallint, sqlc.arg(trust)::text, sqlc.arg(include_globs)::jsonb, now()
)
ON CONFLICT (source_key) DO UPDATE SET
    title = EXCLUDED.title, root_path = EXCLUDED.root_path,
    authority = EXCLUDED.authority, trust = EXCLUDED.trust,
    include_globs = EXCLUDED.include_globs, updated_at = now()
RETURNING source_key, title, root_path, authority, trust, include_globs, last_indexed_at;

-- name: RagDeleteSource :execrows
DELETE FROM rag_sources WHERE source_key = $1;

-- name: RagTouchSourceIndexedAt :exec
UPDATE rag_sources
SET last_indexed_at = now(), updated_at = now()
WHERE source_key = $1;

-- name: RagListDocsBySource :many
SELECT id, rel_path, uri, content_sha256 FROM rag_documents
WHERE source_key = $1
ORDER BY rel_path ASC;

-- name: RagListSourceDocuments :many
-- Keep the source and filtered total even when the requested page is empty.
WITH matching AS (
    SELECT id, rel_path, uri, title, size_bytes, updated_at
    FROM rag_documents
    WHERE source_key = sqlc.arg(source_key)::text
      AND (sqlc.arg(filter)::text = '' OR strpos(lower(rel_path), lower(sqlc.arg(filter)::text)) > 0
           OR strpos(lower(title), lower(sqlc.arg(filter)::text)) > 0)
), page AS (
    SELECT id, rel_path, uri, title, size_bytes, updated_at FROM matching
    ORDER BY rel_path LIMIT sqlc.arg(page_limit)::bigint OFFSET sqlc.arg(page_offset)::bigint
)
SELECT s.source_key, s.trust, s.authority, totals.total,
       COALESCE(p.uri, '') AS uri, COALESCE(p.rel_path, '') AS rel_path, COALESCE(p.title, '') AS title,
       COALESCE(p.size_bytes, 0)::bigint AS byte_size, p.updated_at AS indexed_at,
       chunks.total AS chunk_count, chunks.embedded AS embedded_count
FROM rag_sources s
CROSS JOIN (SELECT count(*) AS total FROM matching) totals
LEFT JOIN page p ON true
CROSS JOIN LATERAL (
    SELECT count(*) AS total, count(embedding) AS embedded FROM rag_chunks WHERE doc_id = p.id
) chunks
WHERE s.source_key = sqlc.arg(source_key)::text
ORDER BY p.rel_path;

-- name: RagUpsertDocument :one
INSERT INTO rag_documents (
    source_key, rel_path, uri, title, content_sha256,
    size_bytes, toc_json, raw_markdown, tainted, updated_at
) VALUES (
    sqlc.arg(source_key)::text, sqlc.arg(rel_path)::text, sqlc.arg(uri)::text, sqlc.arg(title)::text,
    sqlc.arg(content_sha256)::text, sqlc.arg(size_bytes)::bigint, sqlc.arg(toc_json)::jsonb,
    sqlc.arg(raw_markdown)::text, sqlc.arg(tainted)::boolean, now()
)
ON CONFLICT (source_key, rel_path) DO UPDATE SET
    uri = EXCLUDED.uri, title = EXCLUDED.title,
    content_sha256 = EXCLUDED.content_sha256, size_bytes = EXCLUDED.size_bytes,
    toc_json = EXCLUDED.toc_json, raw_markdown = EXCLUDED.raw_markdown,
    tainted = EXCLUDED.tainted, updated_at = now()
RETURNING id;

-- name: RagDeleteStaleDocuments :exec
DELETE FROM rag_documents
WHERE source_key = sqlc.arg(source_key)::text
  AND NOT (rel_path = ANY(sqlc.arg(keep_rel_paths)::text[]));

-- name: RagGetDocumentByURI :one
SELECT d.id, d.source_key, d.rel_path, d.uri, d.title, d.content_sha256, d.size_bytes,
       d.toc_json, d.raw_markdown, d.tainted, s.authority, s.trust
FROM rag_documents d
JOIN rag_sources s ON s.source_key = d.source_key
WHERE d.uri = $1;

-- name: RagDeleteChunksByDoc :exec
DELETE FROM rag_chunks WHERE doc_id = $1;

-- name: RagInsertChunk :one
INSERT INTO rag_chunks (
    doc_id, source_key, chunk_idx, section_path, content, embed_text,
    embedding, embedding_dim, embedding_model
) VALUES (
    sqlc.arg(doc_id)::bigint, sqlc.arg(source_key)::text, sqlc.arg(chunk_idx)::integer,
    sqlc.arg(section_path)::text, sqlc.arg(content)::text, sqlc.arg(embed_text)::text,
    sqlc.arg(embedding)::bytea, sqlc.arg(embedding_dim)::integer, sqlc.arg(embedding_model)::text
)
RETURNING id;

-- name: RagListUnembeddedChunks :many
SELECT c.id, c.embed_text
FROM rag_chunks c
WHERE (sqlc.arg(source_key)::text = '' OR c.source_key = sqlc.arg(source_key)::text)
  AND (c.embedding IS NULL
       OR (sqlc.arg(target_model)::text <> '' AND c.embedding_model <> sqlc.arg(target_model)::text))
  AND (sqlc.narg(after_id)::bigint IS NULL OR c.id > sqlc.narg(after_id)::bigint)
ORDER BY c.id ASC
LIMIT sqlc.arg(row_limit)::integer;

-- name: RagUpdateChunkEmbedding :exec
UPDATE rag_chunks
SET embedding = sqlc.arg(embedding)::bytea, embedding_dim = sqlc.arg(embedding_dim)::integer,
    embedding_model = sqlc.arg(embedding_model)::text
WHERE id = sqlc.arg(id)::bigint;

-- name: RagListEmbeddedChunks :many
SELECT c.id, c.source_key, c.section_path, c.content, c.embedding,
       d.uri, d.title, d.content_sha256, s.authority, s.trust
FROM rag_chunks c
JOIN rag_documents d ON d.id = c.doc_id
JOIN rag_sources s ON s.source_key = c.source_key
WHERE c.embedding IS NOT NULL
  AND (sqlc.arg(embedding_model)::text = '' OR c.embedding_model = sqlc.arg(embedding_model)::text)
ORDER BY c.id ASC;

-- name: RagSearchLexical :many
WITH q AS (
    SELECT plainto_tsquery('russian', sqlc.arg(query)::text) AS q_ru,
           plainto_tsquery('simple', sqlc.arg(query)::text) AS q_simple,
           sqlc.arg(query)::text AS raw_q
)
SELECT c.id, c.source_key, c.section_path, c.content,
       d.uri, d.title, d.content_sha256, s.authority, s.trust,
       (
           ts_rank_cd(c.tsv, q.q_ru) +
           ts_rank_cd(c.tsv, q.q_simple) +
           CASE WHEN ctx_next.similarity(c.content, q.raw_q) > 0.08
                THEN ctx_next.similarity(c.content, q.raw_q) ELSE 0 END
       )::double precision AS lex_score
FROM rag_chunks c
JOIN rag_documents d ON d.id = c.doc_id
JOIN rag_sources s ON s.source_key = c.source_key, q
WHERE (sqlc.arg(source_key)::text = '' OR c.source_key = sqlc.arg(source_key)::text)
  AND (sqlc.arg(authority)::smallint = 0 OR s.authority = sqlc.arg(authority)::smallint)
  AND (c.tsv @@ q.q_ru OR c.tsv @@ q.q_simple OR ctx_next.similarity(c.content, q.raw_q) > 0.08)
ORDER BY lex_score DESC, s.authority ASC, c.id ASC
LIMIT sqlc.arg(row_limit)::integer;
