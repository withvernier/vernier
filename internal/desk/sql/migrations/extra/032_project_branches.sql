ALTER TABLE IF EXISTS desk_project
    ADD COLUMN IF NOT EXISTS base_branch text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS active_branch text NOT NULL DEFAULT '';

ALTER TABLE IF EXISTS search_chunks
    ADD COLUMN IF NOT EXISTS branch text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_search_chunks_repo_branch_sha
    ON search_chunks(repo_key, branch, commit_sha);
