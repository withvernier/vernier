-- A contiguous sequence of start/submit actions on a task. Any other
-- change to item.updated_rev breaks the sequence, including pre-upgrade data.
CREATE TABLE IF NOT EXISTS task_part_revisions (
    task_id uuid PRIMARY KEY REFERENCES item(task_id) ON DELETE CASCADE,
    floor_rev bigint NOT NULL,
    last_rev bigint NOT NULL,
    part_revs jsonb NOT NULL
);
