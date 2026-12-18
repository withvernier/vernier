ALTER TABLE ctx_next.item ADD COLUMN IF NOT EXISTS task_rev bigint NOT NULL DEFAULT 1;
ALTER TABLE ctx_next.item ADD COLUMN IF NOT EXISTS updated_rev bigint NOT NULL DEFAULT 0;
UPDATE ctx_next.item
SET updated_rev = COALESCE((SELECT rev FROM ctx_next.desk_meta LIMIT 1), 1)
WHERE updated_rev = 0;
