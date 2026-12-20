CREATE TABLE IF NOT EXISTS research_paper_cache (
	paper_id text PRIMARY KEY CHECK (btrim(paper_id) <> ''),
	source text NOT NULL CHECK (source IN ('arxiv', 'openalex')),
	doi text NOT NULL DEFAULT '',
	title text NOT NULL DEFAULT '',
	authors jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(authors) = 'array'),
	published_year integer NOT NULL DEFAULT 0 CHECK (published_year >= 0),
	venue text NOT NULL DEFAULT '',
	citations integer NOT NULL DEFAULT 0 CHECK (citations >= 0),
	url text NOT NULL DEFAULT '',
	abstract text NOT NULL DEFAULT '',
	payload jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
	integrity text NOT NULL DEFAULT 'untrusted' CHECK (integrity = 'untrusted'),
	confidentiality text NOT NULL DEFAULT 'public' CHECK (confidentiality = 'public'),
	tainted boolean NOT NULL DEFAULT false,
	cached_at timestamptz NOT NULL DEFAULT now(),
	expires_at timestamptz NOT NULL DEFAULT (now() + interval '7 days'),
	search_tsv tsvector GENERATED ALWAYS AS (
		setweight(to_tsvector('english', coalesce(title, '')), 'A') ||
		setweight(to_tsvector('simple', coalesce(paper_id, '') || ' ' || coalesce(doi, '') || ' ' || coalesce(venue, '')), 'B') ||
		setweight(to_tsvector('english', coalesce(abstract, '')), 'C')
	) STORED
);

CREATE INDEX IF NOT EXISTS idx_research_paper_cache_tsv
	ON research_paper_cache USING GIN (search_tsv);

CREATE INDEX IF NOT EXISTS idx_research_paper_cache_doi
	ON research_paper_cache (lower(doi))
	WHERE doi <> '';

CREATE INDEX IF NOT EXISTS idx_research_paper_cache_expires
	ON research_paper_cache (expires_at);

CREATE TABLE IF NOT EXISTS research_query_cache (
	query_hash text PRIMARY KEY CHECK (btrim(query_hash) <> ''),
	query_text text NOT NULL CHECK (btrim(query_text) <> ''),
	sources jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(sources) = 'array'),
	paper_ids jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(paper_ids) = 'array'),
	payload jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
	cached_at timestamptz NOT NULL DEFAULT now(),
	expires_at timestamptz NOT NULL DEFAULT (now() + interval '24 hours')
);

CREATE INDEX IF NOT EXISTS idx_research_query_cache_expires
	ON research_query_cache (expires_at);
