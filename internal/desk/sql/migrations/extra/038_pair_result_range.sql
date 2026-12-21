CREATE TABLE IF NOT EXISTS pair_result_range (
	request_id bigint PRIMARY KEY REFERENCES review_request(id),
	repo text NOT NULL CHECK (btrim(repo) <> ''),
	base_sha text NOT NULL CHECK (base_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	tip_sha text NOT NULL CHECK (tip_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	tree_sha text NOT NULL CHECK (tree_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
	commits jsonb NOT NULL CHECK (jsonb_typeof(commits) = 'array' AND jsonb_array_length(commits) > 0),
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_pair_result_range_repo_tip ON pair_result_range(repo, tip_sha);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON pair_result_range
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
