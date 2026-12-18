SELECT count(*) = 2
FROM information_schema.columns
WHERE table_schema = 'ctx_next'
  AND table_name = 'item'
  AND column_name IN ('task_rev', 'updated_rev');
