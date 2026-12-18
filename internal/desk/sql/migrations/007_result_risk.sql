CREATE TABLE IF NOT EXISTS desk_result_risk (
	request_id bigint PRIMARY KEY REFERENCES review_request(id),
	profile jsonb NOT NULL
);
