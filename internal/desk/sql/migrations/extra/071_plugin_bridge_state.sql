-- ADR-0067: Universal PostgreSQL state for chat.interactive plugin bridges
-- (cursor, reply correlation map, deduplicated decisions, and extensible metadata)
-- scoped by (project_id, plugin_id), with idempotent backfill from telegram_bridge_state.

CREATE TABLE IF NOT EXISTS plugin_bridge_state (
	project_id text NOT NULL CHECK (btrim(project_id) <> ''),
	plugin_id text NOT NULL CHECK (
		plugin_id ~ '^[a-z0-9][a-z0-9._-]{1,63}$'
		AND strpos(plugin_id, '..') = 0
	),
	cursor text NOT NULL DEFAULT '',
	corr_map jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(corr_map) = 'object'),
	seen_decisions jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(seen_decisions) = 'object'),
	metadata jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
	updated_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (project_id, plugin_id)
);

INSERT INTO plugin_bridge_state (
	project_id,
	plugin_id,
	cursor,
	corr_map,
	seen_decisions,
	metadata,
	updated_at
)
SELECT
	project_id,
	plugin_id,
	CASE
		WHEN poll_offset > 0 THEN poll_offset::text
		ELSE ''
	END AS cursor,
	corr_map,
	seen_decisions - '__vrn_meta:developer_mode' AS seen_decisions,
	CASE
		WHEN (seen_decisions ? '__vrn_meta:developer_mode')
			AND (
				(seen_decisions ->> '__vrn_meta:developer_mode') ~ '^[1-9][0-9]*$'
				OR lower(seen_decisions ->> '__vrn_meta:developer_mode') = 'true'
			)
		THEN jsonb_build_object('developer_mode', true)
		ELSE '{}'::jsonb
	END AS metadata,
	updated_at
FROM telegram_bridge_state
ON CONFLICT (project_id, plugin_id) DO NOTHING;
