-- Persistent PostgreSQL state for Telegram bridge long-polling cursor,
-- reply correlation map, and deduplicated callback decisions scoped by
-- (project_id, plugin_id).

CREATE TABLE IF NOT EXISTS telegram_bridge_state (
	project_id text NOT NULL CHECK (btrim(project_id) <> ''),
	plugin_id text NOT NULL CHECK (
		plugin_id ~ '^[a-z0-9][a-z0-9._-]{1,63}$'
		AND strpos(plugin_id, '..') = 0
	),
	poll_offset bigint NOT NULL DEFAULT 0 CHECK (poll_offset >= 0),
	corr_map jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(corr_map) = 'object'),
	seen_decisions jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(seen_decisions) = 'object'),
	updated_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (project_id, plugin_id)
);
