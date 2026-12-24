LOCK TABLE desk_meta IN ACCESS EXCLUSIVE MODE;

DO $$
DECLARE
    row_count bigint;
BEGIN
    SELECT count(*) INTO row_count FROM desk_meta;
    IF row_count <> 1 THEN
        RAISE EXCEPTION 'desk_meta must contain exactly one row (found %)', row_count
            USING ERRCODE = 'check_violation';
    END IF;
END;
$$;

ALTER TABLE desk_meta
    ADD COLUMN id integer DEFAULT 1,
    ADD CONSTRAINT desk_meta_pkey PRIMARY KEY (id),
    ADD CONSTRAINT desk_meta_id_check CHECK (id = 1);

-- Enforce the check on writes while allowing existing self-references to be repaired.
ALTER TABLE coordinator_dispatch
    ADD CONSTRAINT coordinator_dispatch_no_self_resume
    CHECK (resumed_by_dispatch_id <> id) NOT VALID;

UPDATE coordinator_dispatch
SET resumed_by_dispatch_id = NULL
WHERE resumed_by_dispatch_id = id;

ALTER TABLE coordinator_dispatch
    VALIDATE CONSTRAINT coordinator_dispatch_no_self_resume;

CREATE INDEX message_task_task_id_message_id_idx ON message_task (task_id, message_id);
