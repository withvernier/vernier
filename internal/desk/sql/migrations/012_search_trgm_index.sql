CREATE INDEX IF NOT EXISTS idx_search_chunks_trgm ON search_chunks
	USING GIN ((coalesce(title, '') || ' ' || coalesce(heading, '') || ' ' || coalesce(body, '')) ctx_next.gin_trgm_ops);
