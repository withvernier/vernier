-- Private operator hunk notes and tree-structured team review threads (ADR-0062, ADR-0063).
-- Strictly separated from immutable review_diff_comment; server ACL enforces
-- confidentiality = private (project-human-only, ADR-0050).

CREATE TABLE IF NOT EXISTS operator_hunk_note (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	project_id uuid NOT NULL,
	parent_note_id bigint,
	task_id uuid NOT NULL REFERENCES task(id),
	part text NOT NULL DEFAULT '' CHECK (part = '' OR btrim(part) <> ''),
	request_id bigint REFERENCES review_request(id),
	live_snapshot_id bigint CHECK (live_snapshot_id IS NULL OR live_snapshot_id > 0),
	tree_sha text NOT NULL DEFAULT '' CHECK (tree_sha = '' OR tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	repo text NOT NULL CHECK (btrim(repo) <> ''),
	file_path text NOT NULL CHECK (btrim(file_path) <> ''),
	blob_oid text NOT NULL DEFAULT '' CHECK (blob_oid = '' OR blob_oid ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	hunk_header text NOT NULL DEFAULT '',
	hunk_fingerprint text NOT NULL DEFAULT '' CHECK (hunk_fingerprint = '' OR hunk_fingerprint ~ '^[0-9a-f]{64}$'),
	line_key text NOT NULL DEFAULT '',
	author_id text NOT NULL REFERENCES actor(id),
	body text NOT NULL CHECK (btrim(body) <> ''),
	status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'resolved', 'promoted')),
	promoted_comment_id bigint REFERENCES review_diff_comment(id),
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	UNIQUE (id, project_id, task_id),
	FOREIGN KEY (parent_note_id, project_id, task_id)
		REFERENCES operator_hunk_note(id, project_id, task_id) ON DELETE CASCADE,
	CHECK (parent_note_id IS NULL OR parent_note_id <> id),
	CHECK ((status = 'promoted') = (promoted_comment_id IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_operator_hunk_note_task_part_req
	ON operator_hunk_note(project_id, task_id, part, request_id, id);

CREATE INDEX IF NOT EXISTS idx_operator_hunk_note_parent
	ON operator_hunk_note(parent_note_id)
	WHERE parent_note_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_operator_hunk_note_repo_blob
	ON operator_hunk_note(repo, blob_oid)
	WHERE blob_oid <> '';

CREATE INDEX IF NOT EXISTS idx_operator_hunk_note_live_snapshot
	ON operator_hunk_note(live_snapshot_id)
	WHERE live_snapshot_id IS NOT NULL;
