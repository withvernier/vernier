-- name: SearchDeleteChunksByRepoBranch :exec
DELETE FROM search_chunks
WHERE repo_key = $1 AND branch = $2;

-- name: SearchCopyChunks :copyfrom
INSERT INTO search_chunks (
    repo_key, branch, commit_sha, path, chunk_index, uri, title,
    heading, section_anchor, body, content_sha256, trust_zone, doc_tier
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12, $13
);

-- name: SearchHasIndexedChunks :one
SELECT EXISTS(
    SELECT 1
    FROM search_chunks
    WHERE repo_key = $1 AND commit_sha = $2 AND trust_zone = 'confirmed'
) AS exists;

-- name: SearchHasIndexedChunksByBranch :one
SELECT EXISTS(
    SELECT 1
    FROM search_chunks
    WHERE repo_key = $1 AND branch = $2 AND commit_sha = $3 AND trust_zone = 'confirmed'
) AS exists;

-- name: SearchLoadIndexedChunks :many
SELECT c.path, c.chunk_index, c.uri, c.title, c.heading, c.section_anchor, c.body, c.content_sha256, c.trust_zone, c.doc_tier
FROM search_chunks c
WHERE c.repo_key = $1
  AND c.commit_sha = $2
  AND c.trust_zone = 'confirmed'
  AND (
      sqlc.arg(branch)::text = ''
      OR c.branch = sqlc.arg(branch)::text
      OR c.branch = ''
      OR NOT EXISTS (
          SELECT 1
          FROM search_chunks sb
          WHERE sb.repo_key = $1 AND sb.branch = sqlc.arg(branch)::text AND sb.commit_sha = $2 AND sb.trust_zone = 'confirmed'
      )
  )
ORDER BY c.path, c.chunk_index;

-- name: SearchHybridLexicalTrgm :many
WITH q AS (
    SELECT plainto_tsquery('russian', sqlc.arg(query)::text) AS q_ru,
           plainto_tsquery('english', sqlc.arg(query)::text) AS q_en,
           sqlc.arg(query)::text AS raw_q
)
SELECT c.path, c.chunk_index, c.uri, c.title, c.heading, c.section_anchor, c.body, c.content_sha256, c.trust_zone, c.doc_tier,
       (
           ts_rank_cd(c.tsv_ru, q.q_ru) +
           ts_rank_cd(c.tsv_en, q.q_en) +
           CASE WHEN ctx_next.word_similarity(q.raw_q, c.title || ' ' || c.heading || ' ' || c.body) >= 0.30
                THEN ctx_next.word_similarity(q.raw_q, c.title || ' ' || c.heading || ' ' || c.body) * 0.6
                ELSE 0 END +
           CASE WHEN c.title ILIKE sqlc.arg(like_pattern)::text ESCAPE '\' OR c.heading ILIKE sqlc.arg(like_pattern)::text ESCAPE '\' OR c.body ILIKE sqlc.arg(like_pattern)::text ESCAPE '\'
                THEN 0.35 ELSE 0 END
       )::double precision AS lex_score
FROM search_chunks c, q
WHERE c.repo_key = $1
  AND c.commit_sha = $2
  AND c.trust_zone = 'confirmed'
  AND (
      sqlc.arg(branch)::text = ''
      OR c.branch = sqlc.arg(branch)::text
      OR c.branch = ''
      OR NOT EXISTS (
          SELECT 1
          FROM search_chunks sb
          WHERE sb.repo_key = $1 AND sb.branch = sqlc.arg(branch)::text AND sb.commit_sha = $2 AND sb.trust_zone = 'confirmed'
      )
  )
  AND (
      c.tsv_ru @@ q.q_ru
      OR c.tsv_en @@ q.q_en
      OR ctx_next.word_similarity(q.raw_q, c.title || ' ' || c.heading || ' ' || c.body) >= 0.35
      OR c.title ILIKE sqlc.arg(like_pattern)::text ESCAPE '\'
      OR c.heading ILIKE sqlc.arg(like_pattern)::text ESCAPE '\'
      OR c.body ILIKE sqlc.arg(like_pattern)::text ESCAPE '\'
  )
ORDER BY lex_score DESC, c.path ASC, c.chunk_index ASC
LIMIT sqlc.arg(result_limit)::integer;

-- name: SearchHybridLexical :many
WITH q AS (
    SELECT plainto_tsquery('russian', sqlc.arg(query)::text) AS q_ru,
           plainto_tsquery('english', sqlc.arg(query)::text) AS q_en
)
SELECT c.path, c.chunk_index, c.uri, c.title, c.heading, c.section_anchor, c.body, c.content_sha256, c.trust_zone, c.doc_tier,
       (
           ts_rank_cd(c.tsv_ru, q.q_ru) +
           ts_rank_cd(c.tsv_en, q.q_en) +
           CASE WHEN c.title ILIKE sqlc.arg(like_pattern)::text ESCAPE '\' OR c.heading ILIKE sqlc.arg(like_pattern)::text ESCAPE '\' OR c.body ILIKE sqlc.arg(like_pattern)::text ESCAPE '\'
                THEN 0.35 ELSE 0 END
       )::double precision AS lex_score
FROM search_chunks c, q
WHERE c.repo_key = $1
  AND c.commit_sha = $2
  AND c.trust_zone = 'confirmed'
  AND (
      sqlc.arg(branch)::text = ''
      OR c.branch = sqlc.arg(branch)::text
      OR c.branch = ''
      OR NOT EXISTS (
          SELECT 1
          FROM search_chunks sb
          WHERE sb.repo_key = $1 AND sb.branch = sqlc.arg(branch)::text AND sb.commit_sha = $2 AND sb.trust_zone = 'confirmed'
      )
  )
  AND (
      c.tsv_ru @@ q.q_ru
      OR c.tsv_en @@ q.q_en
      OR c.title ILIKE sqlc.arg(like_pattern)::text ESCAPE '\'
      OR c.heading ILIKE sqlc.arg(like_pattern)::text ESCAPE '\'
      OR c.body ILIKE sqlc.arg(like_pattern)::text ESCAPE '\'
  )
ORDER BY lex_score DESC, c.path ASC, c.chunk_index ASC
LIMIT sqlc.arg(result_limit)::integer;

-- name: SearchListChunksWithEmbeddings :many
SELECT DISTINCT ON (c.content_sha256)
    c.content_sha256, c.title, c.heading, c.body, e.vector
FROM search_chunks c
LEFT JOIN search_chunk_embeddings e
    ON e.content_sha256 = c.content_sha256 AND e.model_id = $3
WHERE c.repo_key = $1
  AND c.commit_sha = $2
  AND c.trust_zone = 'confirmed'
  AND (
      sqlc.arg(branch)::text = ''
      OR c.branch = sqlc.arg(branch)::text
      OR c.branch = ''
      OR NOT EXISTS (
          SELECT 1
          FROM search_chunks sb
          WHERE sb.repo_key = $1 AND sb.branch = sqlc.arg(branch)::text AND sb.commit_sha = $2 AND sb.trust_zone = 'confirmed'
      )
  )
ORDER BY c.content_sha256, c.path, c.chunk_index;

-- name: SearchInsertChunkEmbedding :exec
INSERT INTO search_chunk_embeddings (content_sha256, model_id, dims, vector)
VALUES ($1, $2, $3, $4)
ON CONFLICT (content_sha256, model_id) DO NOTHING;
