ALTER TABLE item ADD COLUMN IF NOT EXISTS task_rev bigint NOT NULL DEFAULT 1;
ALTER TABLE item ADD COLUMN IF NOT EXISTS updated_rev bigint NOT NULL DEFAULT 0;
UPDATE item
SET updated_rev = COALESCE((SELECT rev FROM desk_meta LIMIT 1), 1)
WHERE updated_rev = 0;
