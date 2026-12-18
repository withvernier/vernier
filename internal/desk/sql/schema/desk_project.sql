-- Schema-only definition for sqlc type-checking.
-- At runtime desk_project is created dynamically in bindProject() only for project-mode DBs.
CREATE TABLE IF NOT EXISTS desk_project (
	repo text PRIMARY KEY,
	project_id uuid NOT NULL DEFAULT gen_random_uuid(),
	repository_id uuid NOT NULL DEFAULT gen_random_uuid()
);
