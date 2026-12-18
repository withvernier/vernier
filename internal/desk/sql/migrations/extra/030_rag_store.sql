CREATE TABLE IF NOT EXISTS rag_sources (
    source_key TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    root_path TEXT NOT NULL,
    authority SMALLINT NOT NULL CHECK (authority BETWEEN 1 AND 4),
    trust TEXT NOT NULL CHECK (trust IN ('trusted', 'untrusted')),
    include_globs JSONB NOT NULL DEFAULT '[]'::jsonb,
    last_indexed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS rag_documents (
    id BIGSERIAL PRIMARY KEY,
    source_key TEXT NOT NULL REFERENCES rag_sources(source_key) ON DELETE CASCADE,
    rel_path TEXT NOT NULL,
    uri TEXT NOT NULL UNIQUE,
    title TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    size_bytes BIGINT NOT NULL DEFAULT 0,
    toc_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    raw_markdown TEXT NOT NULL DEFAULT '',
    tainted BOOLEAN NOT NULL DEFAULT false,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source_key, rel_path)
);

CREATE TABLE IF NOT EXISTS rag_chunks (
    id BIGSERIAL PRIMARY KEY,
    doc_id BIGINT NOT NULL REFERENCES rag_documents(id) ON DELETE CASCADE,
    source_key TEXT NOT NULL,
    chunk_idx INTEGER NOT NULL,
    section_path TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL,
    embed_text TEXT NOT NULL DEFAULT '',
    tsv tsvector GENERATED ALWAYS AS (
        to_tsvector('simple', coalesce(section_path, '') || ' ' || content) ||
        to_tsvector('russian', coalesce(section_path, '') || ' ' || content)
    ) STORED,
    embedding BYTEA,
    embedding_dim INTEGER NOT NULL DEFAULT 0,
    embedding_model TEXT NOT NULL DEFAULT '',
    UNIQUE (doc_id, chunk_idx)
);

CREATE INDEX IF NOT EXISTS idx_rag_chunks_tsv ON rag_chunks USING GIN (tsv);
CREATE INDEX IF NOT EXISTS idx_rag_chunks_content_trgm ON rag_chunks USING GIN (content ctx_next.gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_rag_chunks_source_key ON rag_chunks (source_key);
CREATE INDEX IF NOT EXISTS idx_rag_documents_source_key ON rag_documents (source_key);
