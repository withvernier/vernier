CREATE TABLE IF NOT EXISTS desk_blobs(
	sha256 text PRIMARY KEY CHECK (sha256 ~ '^[0-9a-f]{64}$'),
	media_type text NOT NULL DEFAULT 'application/octet-stream',
	size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
	data bytea NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now()
);
