ALTER TABLE run_telemetry
    ADD COLUMN telemetry_uuid uuid NOT NULL DEFAULT gen_random_uuid(),
    ADD CONSTRAINT run_telemetry_telemetry_uuid_key UNIQUE (telemetry_uuid);

CREATE INDEX idx_run_telemetry_task_part_created_at
    ON run_telemetry (task_id, part, created_at);
