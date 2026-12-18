CREATE TABLE IF NOT EXISTS search_chunks(
	repo_key text NOT NULL,
	commit_sha text NOT NULL,
	path text NOT NULL,
	chunk_index integer NOT NULL CHECK (chunk_index >= 0),
	uri text NOT NULL,
	title text NOT NULL DEFAULT '',
	heading text NOT NULL DEFAULT '',
	section_anchor text NOT NULL DEFAULT '',
	body text NOT NULL,
	content_sha256 text NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
	trust_zone text NOT NULL DEFAULT 'confirmed' CHECK (trust_zone = 'confirmed'),
	doc_tier text NOT NULL DEFAULT 'doc',
	tsv_ru tsvector GENERATED ALWAYS AS (
		setweight(to_tsvector('russian', coalesce(title, '') || ' ' || coalesce(heading, '')), 'A') ||
		setweight(to_tsvector('russian', coalesce(body, '')), 'B')
	) STORED,
	tsv_en tsvector GENERATED ALWAYS AS (
		setweight(to_tsvector('english', coalesce(title, '') || ' ' || coalesce(heading, '')), 'A') ||
		setweight(to_tsvector('english', coalesce(body, '')), 'B')
	) STORED,
	indexed_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (repo_key, commit_sha, path, chunk_index)
);
CREATE INDEX IF NOT EXISTS idx_search_chunks_repo_sha ON search_chunks(repo_key, commit_sha);
CREATE INDEX IF NOT EXISTS idx_search_chunks_tsv_ru ON search_chunks USING GIN (tsv_ru);
CREATE INDEX IF NOT EXISTS idx_search_chunks_tsv_en ON search_chunks USING GIN (tsv_en);
CREATE INDEX IF NOT EXISTS idx_search_chunks_sha256 ON search_chunks(content_sha256);
CREATE TABLE IF NOT EXISTS search_chunk_embeddings(
	content_sha256 text NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
	model_id text NOT NULL CHECK (btrim(model_id) <> ''),
	dims integer NOT NULL CHECK (dims > 0),
	vector bytea NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (content_sha256, model_id)
);
