-- Queries for internal/desk/api_research.go (VRN-393 Scientific Knowledge Channel)

-- name: ResearchUpsertPaper :exec
INSERT INTO research_paper_cache (
    paper_id, source, doi, title, authors, published_year,
    venue, citations, url, abstract, payload,
    integrity, confidentiality, tainted, cached_at, expires_at
) VALUES (
    sqlc.arg(paper_id)::text,
    sqlc.arg(source)::text,
    sqlc.arg(doi)::text,
    sqlc.arg(title)::text,
    sqlc.arg(authors)::jsonb,
    sqlc.arg(published_year)::integer,
    sqlc.arg(venue)::text,
    sqlc.arg(citations)::integer,
    sqlc.arg(url)::text,
    sqlc.arg(abstract)::text,
    sqlc.arg(payload)::jsonb,
    'untrusted',
    'public',
    sqlc.arg(tainted)::boolean,
    now(),
    sqlc.arg(expires_at)::timestamptz
)
ON CONFLICT (paper_id) DO UPDATE SET
    source = EXCLUDED.source,
    doi = CASE WHEN EXCLUDED.doi <> '' THEN EXCLUDED.doi ELSE research_paper_cache.doi END,
    title = EXCLUDED.title,
    authors = EXCLUDED.authors,
    published_year = EXCLUDED.published_year,
    venue = CASE WHEN EXCLUDED.venue <> '' THEN EXCLUDED.venue ELSE research_paper_cache.venue END,
    citations = GREATEST(research_paper_cache.citations, EXCLUDED.citations),
    url = EXCLUDED.url,
    abstract = EXCLUDED.abstract,
    payload = EXCLUDED.payload,
    tainted = EXCLUDED.tainted,
    cached_at = now(),
    expires_at = EXCLUDED.expires_at;

-- name: ResearchGetPaperByIDOrDOI :one
SELECT paper_id,
       source,
       doi,
       title,
       authors,
       published_year,
       venue,
       citations,
       url,
       abstract,
       payload,
       integrity,
       confidentiality,
       tainted,
       cached_at,
       expires_at,
       (expires_at > now())::boolean AS is_fresh
FROM research_paper_cache
WHERE lower(paper_id) = lower(sqlc.arg(paper_id)::text)
   OR (
       sqlc.arg(doi)::text <> ''
       AND doi <> ''
       AND lower(doi) = lower(sqlc.arg(doi)::text)
   )
   OR (
       sqlc.arg(paper_id)::text LIKE 'arxiv:%'
       AND paper_id LIKE 'arxiv:%'
       AND regexp_replace(lower(paper_id), 'v[0-9]+$', '') = regexp_replace(lower(sqlc.arg(paper_id)::text), 'v[0-9]+$', '')
   )
ORDER BY (expires_at > now()) DESC, cached_at DESC
LIMIT 1;

-- name: ResearchPaperExistsForCitation :one
SELECT EXISTS (
    SELECT 1
    FROM research_paper_cache
    WHERE lower(paper_id) = lower(sqlc.arg(paper_id)::text)
       OR (
           sqlc.arg(doi)::text <> ''
           AND doi <> ''
           AND lower(doi) = lower(sqlc.arg(doi)::text)
       )
       OR (
           sqlc.arg(paper_id)::text LIKE 'arxiv:%'
           AND paper_id LIKE 'arxiv:%'
           AND regexp_replace(lower(paper_id), 'v[0-9]+$', '') = regexp_replace(lower(sqlc.arg(paper_id)::text), 'v[0-9]+$', '')
       )
)::boolean AS exists;

-- name: ResearchGetFreshQueryCache :one
SELECT query_hash, query_text, sources, paper_ids, payload, cached_at, expires_at
FROM research_query_cache
WHERE query_hash = sqlc.arg(query_hash)::text
  AND expires_at > now();

-- name: ResearchUpsertQueryCache :exec
INSERT INTO research_query_cache (
    query_hash, query_text, sources, paper_ids, payload, cached_at, expires_at
) VALUES (
    sqlc.arg(query_hash)::text,
    sqlc.arg(query_text)::text,
    sqlc.arg(sources)::jsonb,
    sqlc.arg(paper_ids)::jsonb,
    sqlc.arg(payload)::jsonb,
    now(),
    sqlc.arg(expires_at)::timestamptz
)
ON CONFLICT (query_hash) DO UPDATE SET
    query_text = EXCLUDED.query_text,
    sources = EXCLUDED.sources,
    paper_ids = EXCLUDED.paper_ids,
    payload = EXCLUDED.payload,
    cached_at = now(),
    expires_at = EXCLUDED.expires_at;

-- name: ResearchSearchPapersOfflineFTS :many
WITH q AS (
    SELECT plainto_tsquery('english', sqlc.arg(query)::text) AS q_en,
           plainto_tsquery('simple', sqlc.arg(query)::text) AS q_simple
)
SELECT p.paper_id,
       p.source,
       p.doi,
       p.title,
       p.authors,
       p.published_year,
       p.venue,
       p.citations,
       p.url,
       p.abstract,
       p.payload,
       p.integrity,
       p.confidentiality,
       p.tainted,
       p.cached_at,
       p.expires_at,
       (ts_rank_cd(p.search_tsv, q.q_en) + ts_rank_cd(p.search_tsv, q.q_simple))::double precision AS rank_score
FROM research_paper_cache p, q
WHERE (
        cardinality(sqlc.arg(sources)::text[]) = 0
        OR p.source = ANY(sqlc.arg(sources)::text[])
      )
  AND (
        p.search_tsv @@ q.q_en
        OR p.search_tsv @@ q.q_simple
      )
ORDER BY rank_score DESC, p.citations DESC, p.cached_at DESC
LIMIT sqlc.arg(row_limit)::integer;
