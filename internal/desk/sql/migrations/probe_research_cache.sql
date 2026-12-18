SELECT (
	to_regclass('ctx_next.research_paper_cache') IS NOT NULL
	AND to_regclass('ctx_next.research_query_cache') IS NOT NULL
	AND (
		SELECT count(*) = 17
		FROM information_schema.columns
		WHERE table_schema = 'ctx_next'
			AND table_name = 'research_paper_cache'
			AND column_name IN (
				'paper_id', 'source', 'doi', 'title', 'authors',
				'published_year', 'venue', 'citations', 'url', 'abstract',
				'payload', 'integrity', 'confidentiality', 'tainted',
				'cached_at', 'expires_at', 'search_tsv'
			)
	)
	AND (
		SELECT count(*) = 7
		FROM information_schema.columns
		WHERE table_schema = 'ctx_next'
			AND table_name = 'research_query_cache'
			AND column_name IN (
				'query_hash', 'query_text', 'sources', 'paper_ids',
				'payload', 'cached_at', 'expires_at'
			)
	)
);
