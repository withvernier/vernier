CREATE TABLE IF NOT EXISTS reply(
	letter_id bigint PRIMARY KEY REFERENCES letter,
	parent_id bigint NOT NULL REFERENCES letter,
	CHECK (parent_id < letter_id)
);
