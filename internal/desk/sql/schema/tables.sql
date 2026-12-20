CREATE TABLE desk_meta(schema_version int NOT NULL, rev bigint NOT NULL);
INSERT INTO desk_meta VALUES(1,1);
CREATE TABLE item(
 task_id uuid PRIMARY KEY REFERENCES task,
 number int GENERATED ALWAYS AS IDENTITY (START WITH 101) UNIQUE,
 repo text NOT NULL DEFAULT '',branch text NOT NULL DEFAULT '',
 task_rev bigint NOT NULL DEFAULT 1,
 updated_rev bigint NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE letter(
 id bigint PRIMARY KEY REFERENCES message, sender text NOT NULL,
 title text NOT NULL, body text NOT NULL,private boolean NOT NULL,
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','accepted','dismissed','linked')),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE note(
 id bigint PRIMARY KEY REFERENCES source_version,
 title text NOT NULL, body text NOT NULL
);
CREATE TABLE submission(
 request_id bigint PRIMARY KEY REFERENCES review_request,
 body text NOT NULL
);
