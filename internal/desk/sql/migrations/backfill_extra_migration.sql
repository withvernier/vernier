INSERT INTO ctx_next.desk_extra_migrations (version_id, is_applied)
SELECT $1, true
WHERE NOT EXISTS (
	SELECT 1 FROM ctx_next.desk_extra_migrations
	WHERE version_id = $1 AND is_applied = true
);
