CREATE TABLE IF NOT EXISTS review_request_git_snapshot (
	request_id bigint PRIMARY KEY REFERENCES review_request(id),
	repo text NOT NULL CHECK (btrim(repo) <> ''),
	base_sha text NOT NULL DEFAULT '' CHECK (base_sha = '' OR base_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	base_tree_sha text NOT NULL DEFAULT '' CHECK (base_tree_sha = '' OR base_tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	head_sha text NOT NULL CHECK (head_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	tree_sha text NOT NULL CHECK (tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	file_blobs jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(file_blobs) = 'object'),
	created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_review_request_git_snapshot_repo_tree
	ON review_request_git_snapshot(repo, tree_sha);

CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON review_request_git_snapshot
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
