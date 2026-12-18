CREATE TABLE IF NOT EXISTS harness_merge_log(
	id bigserial PRIMARY KEY,
	repo text NOT NULL,
	branch text NOT NULL,
	applied_sha text NOT NULL,
	source_sha text NOT NULL DEFAULT '',
	merge_kind text NOT NULL CHECK (merge_kind IN ('ff','three_way','pair')),
	task_id uuid REFERENCES task(id),
	request_id bigint REFERENCES review_request(id),
	recorded_at timestamptz NOT NULL DEFAULT now(),
	UNIQUE(repo, branch, applied_sha)
);
CREATE TABLE IF NOT EXISTS git_main_cursor(
	repo text NOT NULL,
	branch text NOT NULL,
	last_seen_sha text NOT NULL,
	updated_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY(repo, branch)
);
CREATE TABLE IF NOT EXISTS git_oob_commit(
	id bigserial PRIMARY KEY,
	repo text NOT NULL,
	branch text NOT NULL,
	commit_sha text NOT NULL,
	parent_sha text NOT NULL DEFAULT '',
	author text NOT NULL DEFAULT '',
	committed_at timestamptz,
	subject text NOT NULL DEFAULT '',
	files jsonb NOT NULL DEFAULT '[]'::jsonb,
	affected_c4 jsonb NOT NULL DEFAULT '[]'::jsonb,
	affected_specs jsonb NOT NULL DEFAULT '[]'::jsonb,
	affected_adrs jsonb NOT NULL DEFAULT '[]'::jsonb,
	active_task_overlaps jsonb NOT NULL DEFAULT '[]'::jsonb,
	reflexion_ok boolean,
	letter_id bigint REFERENCES letter(id),
	status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','linked','task_created','dismissed')),
	linked_task_id uuid REFERENCES task(id),
	detected_at timestamptz NOT NULL DEFAULT now(),
	UNIQUE(repo, branch, commit_sha)
);
ALTER TABLE message_provenance DROP CONSTRAINT IF EXISTS message_provenance_channel_check;
ALTER TABLE message_provenance ADD CONSTRAINT message_provenance_channel_check
	CHECK (channel IN ('local','system','eml','jira','messenger','mcp','git'));
