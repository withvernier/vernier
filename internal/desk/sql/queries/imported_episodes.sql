-- name: InsertImportedEpisode :execrows
-- Desk supplies its verified project ID, the validated canonical trace, and a
-- lowercase SHA-256 session ID hash (empty when the source has no stable ID).
INSERT INTO coordinator_journal (
	entry_date, kind, title, body_markdown,
	import_project_id, import_source, import_provenance, import_observed_at, import_dedup_key, import_trace
)
VALUES (
	(sqlc.arg(observed_at)::timestamptz AT TIME ZONE 'UTC')::date,
	'external_episode', 'Imported episode', 'External agent observation',
	sqlc.arg(desk_project_id)::uuid,
	sqlc.arg(source)::text,
	'untrusted',
	sqlc.arg(observed_at)::timestamptz,
	CASE WHEN sqlc.arg(session_id_hash)::text <> '' THEN 'session:' || sqlc.arg(session_id_hash)::text
		ELSE 'trace:' || encode(sha256(convert_to(sqlc.arg(canonical_trace)::text, 'UTF8')), 'hex')
	END,
	sqlc.arg(canonical_trace)::text::json
)
ON CONFLICT (import_project_id, import_source, import_dedup_key)
	WHERE kind = 'external_episode'
DO NOTHING;
