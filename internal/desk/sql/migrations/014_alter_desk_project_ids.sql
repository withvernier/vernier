ALTER TABLE desk_project
    ADD COLUMN IF NOT EXISTS project_id uuid NOT NULL DEFAULT gen_random_uuid(),
    ADD COLUMN IF NOT EXISTS repository_id uuid NOT NULL DEFAULT gen_random_uuid();
