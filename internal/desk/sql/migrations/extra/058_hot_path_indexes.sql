CREATE INDEX IF NOT EXISTS idx_message_thread_key
    ON message (thread_key);

CREATE INDEX IF NOT EXISTS idx_task_open_id
    ON task (id)
    WHERE closed_status IS NULL;

CREATE INDEX IF NOT EXISTS idx_item_repo_branch
    ON item (repo, branch);

CREATE INDEX IF NOT EXISTS idx_item_updated_rev_number
    ON item (updated_rev DESC, number DESC);

CREATE INDEX IF NOT EXISTS idx_review_request_task_id_desc
    ON review_request (task_id, id DESC);

CREATE INDEX IF NOT EXISTS idx_review_request_plan_rev_desc
    ON review_request (task_id, plan_rev DESC)
    WHERE part IS NULL;

CREATE INDEX IF NOT EXISTS idx_run_check_outcome_part_check_id_desc
    ON run_check_outcome (task_id, plan_rev, part, check_key, id DESC);

CREATE INDEX IF NOT EXISTS idx_git_proof_repo_branch
    ON git_proof (repo, branch);

CREATE INDEX IF NOT EXISTS idx_git_oob_commit_detected_at_desc
    ON git_oob_commit (detected_at DESC, id DESC);
