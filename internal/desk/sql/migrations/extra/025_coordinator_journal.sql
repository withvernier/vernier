CREATE TABLE IF NOT EXISTS coordinator_journal (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	entry_date date NOT NULL DEFAULT CURRENT_DATE,
	kind text NOT NULL CHECK (kind IN ('note', 'wave_summary', 'daily_digest', 'operator_note')),
	title text NOT NULL CHECK (btrim(title) <> ''),
	body_markdown text NOT NULL CHECK (btrim(body_markdown) <> ''),
	facts_json jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(facts_json) = 'object'),
	refs_json jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(refs_json) IN ('array', 'object')),
	skill_sha text NOT NULL DEFAULT '',
	turn_id bigint REFERENCES coordinator_turn(id) ON DELETE SET NULL,
	confidentiality text NOT NULL DEFAULT 'public' CHECK (confidentiality = 'public'),
	pinned boolean NOT NULL DEFAULT false,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	search_tsv tsvector GENERATED ALWAYS AS (
		setweight(to_tsvector('russian', coalesce(title, '')), 'A') ||
		setweight(to_tsvector('russian', coalesce(body_markdown, '')), 'B') ||
		setweight(to_tsvector('simple', coalesce(title, '') || ' ' || coalesce(body_markdown, '') || ' ' || coalesce(refs_json::text, '')), 'C')
	) STORED
);

CREATE INDEX IF NOT EXISTS coordinator_journal_date_idx
	ON coordinator_journal(entry_date DESC, id DESC);

CREATE INDEX IF NOT EXISTS coordinator_journal_pinned_idx
	ON coordinator_journal(pinned, entry_date DESC, id DESC)
	WHERE pinned = true;

CREATE INDEX IF NOT EXISTS coordinator_journal_search_tsv_idx
	ON coordinator_journal USING GIN (search_tsv);
