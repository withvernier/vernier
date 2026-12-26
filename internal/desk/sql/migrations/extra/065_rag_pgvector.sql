-- ADR-0059: Optional pgvector backend for external PostgreSQL 17.
-- Preserves zero-config local PostgreSQL 17 when the pgvector extension is absent.

CREATE OR REPLACE PROCEDURE ctx_next.rag_pgvector_status(
    OUT available boolean,
    OUT ext_schema text,
    OUT ext_version text
)
LANGUAGE plpgsql
AS $$
BEGIN
    SELECT n.nspname, e.extversion
    INTO ext_schema, ext_version
    FROM pg_extension e
    JOIN pg_namespace n ON n.oid = e.extnamespace
    WHERE e.extname = 'vector'
    LIMIT 1;

    ext_schema := COALESCE(ext_schema, '');
    ext_version := COALESCE(ext_version, '');
    available := (ext_schema <> '' AND to_regclass('ctx_next.rag_chunk_pgvectors') IS NOT NULL);
END;
$$;

DO $$
DECLARE
    ext_schema text;
    has_available boolean;
    vec_type text;
BEGIN
    SELECT n.nspname
    INTO ext_schema
    FROM pg_extension e
    JOIN pg_namespace n ON n.oid = e.extnamespace
    WHERE e.extname = 'vector'
    LIMIT 1;

    IF ext_schema IS NULL THEN
        SELECT EXISTS (
            SELECT 1 FROM pg_available_extensions WHERE name = 'vector'
        )
        INTO has_available;

        IF has_available THEN
            BEGIN
                CREATE EXTENSION IF NOT EXISTS vector WITH SCHEMA ctx_next;
            EXCEPTION
                WHEN insufficient_privilege OR undefined_file OR feature_not_supported THEN
                    NULL;
            END;

            SELECT n.nspname
            INTO ext_schema
            FROM pg_extension e
            JOIN pg_namespace n ON n.oid = e.extnamespace
            WHERE e.extname = 'vector'
            LIMIT 1;
        END IF;
    END IF;

    IF ext_schema IS NULL THEN
        RETURN;
    END IF;

    vec_type := format('%I.vector', ext_schema);

    EXECUTE format($ddl$
        CREATE TABLE IF NOT EXISTS ctx_next.rag_chunk_pgvectors (
            chunk_id BIGINT PRIMARY KEY REFERENCES ctx_next.rag_chunks(id) ON DELETE CASCADE,
            embedding_model TEXT NOT NULL,
            embedding_dim INTEGER NOT NULL CHECK (embedding_dim > 0),
            embedding %s NOT NULL,
            updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
        )
    $ddl$, vec_type);

    EXECUTE $ddl$
        CREATE INDEX IF NOT EXISTS idx_rag_chunk_pgvectors_model_dim
            ON ctx_next.rag_chunk_pgvectors (embedding_model, embedding_dim)
    $ddl$;

    EXECUTE format($ddl$
        CREATE OR REPLACE PROCEDURE ctx_next.rag_pgvector_upsert(
            IN p_chunk_id bigint,
            IN p_model text,
            IN p_dim integer,
            IN p_vec %s
        )
        LANGUAGE plpgsql
        AS $proc$
        BEGIN
            INSERT INTO ctx_next.rag_chunk_pgvectors (
                chunk_id, embedding_model, embedding_dim, embedding, updated_at
            ) VALUES (
                p_chunk_id, p_model, p_dim, p_vec, now()
            )
            ON CONFLICT (chunk_id) DO UPDATE SET
                embedding_model = EXCLUDED.embedding_model,
                embedding_dim = EXCLUDED.embedding_dim,
                embedding = EXCLUDED.embedding,
                updated_at = now();
        END;
        $proc$;
    $ddl$, vec_type);

    EXECUTE $ddl$
        CREATE OR REPLACE PROCEDURE ctx_next.rag_pgvector_count(
            IN p_model text,
            OUT total bigint
        )
        LANGUAGE plpgsql
        AS $proc$
        BEGIN
            SELECT count(*)::bigint
            INTO total
            FROM ctx_next.rag_chunk_pgvectors
            WHERE p_model = '' OR embedding_model = p_model;
        END;
        $proc$;
    $ddl$;

    EXECUTE format($ddl$
        CREATE OR REPLACE PROCEDURE ctx_next.rag_pgvector_search(
            IN p_query %s,
            IN p_model text,
            IN p_dim integer,
            IN p_source_key text,
            IN p_authority smallint,
            IN p_limit integer,
            OUT hits jsonb
        )
        LANGUAGE plpgsql
        AS $proc$
        BEGIN
            SELECT COALESCE(jsonb_agg(row_to_json(t)), '[]'::jsonb)
            INTO hits
            FROM (
                SELECT
                    c.id AS chunk_id,
                    d.uri AS doc_uri,
                    c.source_key,
                    s.authority,
                    c.section_path,
                    c.content,
                    d.title,
                    d.content_sha256,
                    s.trust,
                    (1.0 - (v.embedding OPERATOR(%I.<=>) p_query))::double precision AS score
                FROM ctx_next.rag_chunk_pgvectors v
                JOIN ctx_next.rag_chunks c ON c.id = v.chunk_id
                JOIN ctx_next.rag_documents d ON d.id = c.doc_id
                JOIN ctx_next.rag_sources s ON s.source_key = c.source_key
                WHERE v.embedding_model = p_model
                  AND v.embedding_dim = p_dim
                  AND (p_source_key = '' OR c.source_key = p_source_key)
                  AND (p_authority = 0 OR s.authority = p_authority)
                ORDER BY (v.embedding OPERATOR(%I.<=>) p_query) ASC, s.authority ASC, c.id ASC
                LIMIT GREATEST(p_limit, 1)
            ) t;
        END;
        $proc$;
    $ddl$, vec_type, ext_schema, ext_schema);
END;
$$;
