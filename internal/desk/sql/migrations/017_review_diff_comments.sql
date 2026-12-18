CREATE TABLE IF NOT EXISTS review_diff_comment (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	request_id bigint NOT NULL REFERENCES review_request(id),
	file_path text NOT NULL CHECK (btrim(file_path) <> ''),
	line_number integer NOT NULL CHECK (line_number >= 1),
	line_key text NOT NULL DEFAULT '',
	commit_sha text NOT NULL DEFAULT '',
	body text NOT NULL CHECK (btrim(body) <> ''),
	author text NOT NULL DEFAULT 'Вы',
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS review_diff_comment_req ON review_diff_comment(request_id, id);
CREATE OR REPLACE TRIGGER immutable BEFORE UPDATE OR DELETE ON review_diff_comment
	FOR EACH ROW EXECUTE FUNCTION reject_edit();
