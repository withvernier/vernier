-- ADR-0064: Out-of-process plugin platform trust pins, schema-validated config,
-- and AES-256-GCM encrypted secrets scoped by (project_id, plugin_id, field_name).

CREATE TABLE IF NOT EXISTS plugin_trust_pin (
	project_id text NOT NULL CHECK (btrim(project_id) <> ''),
	plugin_id text NOT NULL CHECK (
		plugin_id ~ '^[a-z0-9][a-z0-9._-]{1,63}$'
		AND strpos(plugin_id, '..') = 0
	),
	version text NOT NULL DEFAULT '' CHECK (version = '' OR btrim(version) <> ''),
	binary_sha256 text NOT NULL CHECK (binary_sha256 ~ '^[0-9a-f]{64}$'),
	tool_schema_sha256 text NOT NULL DEFAULT '' CHECK (
		tool_schema_sha256 = '' OR tool_schema_sha256 ~ '^[0-9a-f]{64}$'
	),
	permissions_digest text NOT NULL DEFAULT '' CHECK (
		permissions_digest = '' OR permissions_digest ~ '^[0-9a-f]{64}$'
	),
	state text NOT NULL DEFAULT 'disabled' CHECK (
		state IN ('pending_operator_approval', 'disabled', 'ready', 'degraded_open', 'paused_drift')
	),
	approved_by text NOT NULL CHECK (btrim(approved_by) <> ''),
	approved_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (project_id, plugin_id)
);

CREATE INDEX IF NOT EXISTS idx_plugin_trust_pin_project_state
	ON plugin_trust_pin (project_id, state, plugin_id);

CREATE TABLE IF NOT EXISTS plugin_config (
	project_id text NOT NULL CHECK (btrim(project_id) <> ''),
	plugin_id text NOT NULL CHECK (
		plugin_id ~ '^[a-z0-9][a-z0-9._-]{1,63}$'
		AND strpos(plugin_id, '..') = 0
	),
	enabled boolean NOT NULL DEFAULT false,
	config_json jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(config_json) = 'object'),
	config_sha256 text NOT NULL DEFAULT '' CHECK (
		config_sha256 = '' OR config_sha256 ~ '^[0-9a-f]{64}$'
	),
	updated_by text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (project_id, plugin_id)
);

CREATE INDEX IF NOT EXISTS idx_plugin_config_project_enabled
	ON plugin_config (project_id, plugin_id)
	WHERE enabled;

CREATE TABLE IF NOT EXISTS plugin_encrypted_secret (
	project_id text NOT NULL CHECK (btrim(project_id) <> ''),
	plugin_id text NOT NULL CHECK (
		plugin_id ~ '^[a-z0-9][a-z0-9._-]{1,63}$'
		AND strpos(plugin_id, '..') = 0
	),
	field_name text NOT NULL CHECK (field_name ~ '^[a-z][a-z0-9_]{0,63}$'),
	key_id text NOT NULL CHECK (btrim(key_id) <> ''),
	nonce bytea NOT NULL CHECK (octet_length(nonce) = 12),
	ciphertext bytea NOT NULL CHECK (octet_length(ciphertext) >= 16),
	updated_by text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (project_id, plugin_id, field_name)
);

CREATE INDEX IF NOT EXISTS idx_plugin_encrypted_secret_project_key_id
	ON plugin_encrypted_secret (project_id, key_id, plugin_id, field_name);
