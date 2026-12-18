-- name: CoordinatorJournalInsert :one
INSERT INTO coordinator_journal (
	entry_date, kind, title, body_markdown, facts_json, refs_json,
	skill_sha, turn_id, confidentiality, pinned
)
VALUES (
	sqlc.arg(entry_date)::text::date,
	sqlc.arg(kind)::text,
	sqlc.arg(title)::text,
	sqlc.arg(body_markdown)::text,
	sqlc.arg(facts_json)::jsonb,
	sqlc.arg(refs_json)::jsonb,
	sqlc.arg(skill_sha)::text,
	sqlc.narg(turn_id)::bigint,
	'public',
	sqlc.arg(pinned)::boolean
)
RETURNING id,
	to_char(entry_date, 'YYYY-MM-DD')::text AS entry_date,
	kind, title, body_markdown, facts_json, refs_json,
	skill_sha, turn_id, confidentiality, pinned, created_at, updated_at;

-- name: CoordinatorJournalGetByID :one
SELECT id,
	to_char(entry_date, 'YYYY-MM-DD')::text AS entry_date,
	kind, title, body_markdown, facts_json, refs_json,
	skill_sha, turn_id, confidentiality, pinned, created_at, updated_at
FROM coordinator_journal
WHERE id = $1;

-- name: CoordinatorJournalList :many
SELECT id,
	to_char(entry_date, 'YYYY-MM-DD')::text AS entry_date,
	kind, title, body_markdown, facts_json, refs_json,
	skill_sha, turn_id, confidentiality, pinned, created_at, updated_at
FROM coordinator_journal
WHERE (sqlc.arg(kind_filter)::text = '' OR kind = sqlc.arg(kind_filter)::text)
	AND (NOT sqlc.arg(pinned_only)::boolean OR pinned = true)
	AND (sqlc.arg(entry_date_filter)::text = '' OR entry_date = NULLIF(sqlc.arg(entry_date_filter)::text, '')::date)
	AND (sqlc.arg(date_from)::text = '' OR entry_date >= NULLIF(sqlc.arg(date_from)::text, '')::date)
	AND (sqlc.arg(date_to)::text = '' OR entry_date <= NULLIF(sqlc.arg(date_to)::text, '')::date)
	AND (
		sqlc.arg(search_query)::text = ''
		OR search_tsv @@ websearch_to_tsquery('russian', sqlc.arg(search_query)::text)
		OR search_tsv @@ websearch_to_tsquery('simple', sqlc.arg(search_query)::text)
		OR title ILIKE '%' || sqlc.arg(search_query)::text || '%'
		OR body_markdown ILIKE '%' || sqlc.arg(search_query)::text || '%'
		OR refs_json::text ILIKE '%' || sqlc.arg(search_query)::text || '%'
	)
ORDER BY entry_date DESC, created_at DESC, id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: CoordinatorJournalCount :one
SELECT count(*)::bigint
FROM coordinator_journal
WHERE (sqlc.arg(kind_filter)::text = '' OR kind = sqlc.arg(kind_filter)::text)
	AND (NOT sqlc.arg(pinned_only)::boolean OR pinned = true)
	AND (sqlc.arg(entry_date_filter)::text = '' OR entry_date = NULLIF(sqlc.arg(entry_date_filter)::text, '')::date)
	AND (sqlc.arg(date_from)::text = '' OR entry_date >= NULLIF(sqlc.arg(date_from)::text, '')::date)
	AND (sqlc.arg(date_to)::text = '' OR entry_date <= NULLIF(sqlc.arg(date_to)::text, '')::date)
	AND (
		sqlc.arg(search_query)::text = ''
		OR search_tsv @@ websearch_to_tsquery('russian', sqlc.arg(search_query)::text)
		OR search_tsv @@ websearch_to_tsquery('simple', sqlc.arg(search_query)::text)
		OR title ILIKE '%' || sqlc.arg(search_query)::text || '%'
		OR body_markdown ILIKE '%' || sqlc.arg(search_query)::text || '%'
		OR refs_json::text ILIKE '%' || sqlc.arg(search_query)::text || '%'
	);

-- name: CoordinatorJournalSetPinned :one
UPDATE coordinator_journal
SET pinned = $2,
	updated_at = now()
WHERE id = $1
RETURNING id,
	to_char(entry_date, 'YYYY-MM-DD')::text AS entry_date,
	kind, title, body_markdown, facts_json, refs_json,
	skill_sha, turn_id, confidentiality, pinned, created_at, updated_at;

-- name: CoordinatorJournalListPinned :many
SELECT id,
	to_char(entry_date, 'YYYY-MM-DD')::text AS entry_date,
	kind, title, body_markdown, facts_json, refs_json,
	skill_sha, turn_id, confidentiality, pinned, created_at, updated_at
FROM coordinator_journal
WHERE pinned = true AND confidentiality = 'public'
ORDER BY entry_date DESC, created_at DESC, id DESC
LIMIT $1;

-- name: CoordinatorJournalListRecent :many
SELECT id,
	to_char(entry_date, 'YYYY-MM-DD')::text AS entry_date,
	kind, title, body_markdown, facts_json, refs_json,
	skill_sha, turn_id, confidentiality, pinned, created_at, updated_at
FROM coordinator_journal
WHERE confidentiality = 'public'
ORDER BY entry_date DESC, created_at DESC, id DESC
LIMIT $1;

-- name: CoordinatorJournalListByDate :many
SELECT id,
	to_char(entry_date, 'YYYY-MM-DD')::text AS entry_date,
	kind, title, body_markdown, facts_json, refs_json,
	skill_sha, turn_id, confidentiality, pinned, created_at, updated_at
FROM coordinator_journal
WHERE entry_date = sqlc.arg(entry_date)::text::date
	AND confidentiality = 'public'
ORDER BY created_at ASC, id ASC;

-- name: CoordinatorJournalFactsMerges :many
SELECT COALESCE(i.number, 0)::integer AS number,
	COALESCE(r.part, '')::text AS part,
	gp.reviewed_commit,
	gp.branch,
	gp.observed_at
FROM git_proof gp
JOIN review_request r ON r.id = gp.request_id
JOIN item i ON i.task_id = r.task_id
WHERE gp.observed_at >= sqlc.arg(day_start)::timestamptz
	AND gp.observed_at < sqlc.arg(day_end)::timestamptz
ORDER BY gp.observed_at ASC;

-- name: CoordinatorJournalFactsL4Returns :one
SELECT count(*)::bigint
FROM decision d
JOIN review_request r ON r.id = d.request_id
WHERE d.verdict = 'return'
	AND r.part IS NOT NULL
	AND d.decided_at >= sqlc.arg(day_start)::timestamptz
	AND d.decided_at < sqlc.arg(day_end)::timestamptz;

-- name: CoordinatorJournalFactsReturnMergeCmds :one
SELECT count(*)::bigint
FROM desk_commands
WHERE operation = 'return_merge'
	AND status = 'succeeded'
	AND created_at >= sqlc.arg(day_start)::timestamptz
	AND created_at < sqlc.arg(day_end)::timestamptz;

-- name: CoordinatorJournalFactsDispatches :many
SELECT id, task_key, part_key, status, error_message, updated_at
FROM coordinator_dispatch
WHERE updated_at >= sqlc.arg(day_start)::timestamptz
	AND updated_at < sqlc.arg(day_end)::timestamptz
ORDER BY id ASC;

-- name: CoordinatorJournalFactsCardDecisions :many
SELECT id, kind, status, task_key, title, decided_at
FROM coordinator_action_card
WHERE confidentiality = 'public'
	AND decided_at IS NOT NULL
	AND decided_at >= sqlc.arg(day_start)::timestamptz
	AND decided_at < sqlc.arg(day_end)::timestamptz
ORDER BY id ASC;

-- name: CoordinatorJournalFactsRunTokens :one
SELECT COALESCE(SUM(tokens_in), 0)::bigint AS tokens_in,
	COALESCE(SUM(tokens_out), 0)::bigint AS tokens_out
FROM run_telemetry
WHERE created_at >= sqlc.arg(day_start)::timestamptz
	AND created_at < sqlc.arg(day_end)::timestamptz;

-- name: CoordinatorJournalFactsSessionTokens :one
SELECT COALESCE(SUM(tokens_in), 0)::bigint AS tokens_in,
	COALESCE(SUM(tokens_out), 0)::bigint AS tokens_out
FROM coordinator_session
WHERE updated_at >= sqlc.arg(day_start)::timestamptz
	AND updated_at < sqlc.arg(day_end)::timestamptz;

-- name: CoordinatorJournalFactsConfirmedFrictions :many
SELECT entity_key, title
FROM context_zones
WHERE zone = 'confirmed'
	AND entity_type = 'friction'
	AND updated_at >= sqlc.arg(day_start)::timestamptz
	AND updated_at < sqlc.arg(day_end)::timestamptz
ORDER BY id ASC;

-- name: CoordinatorJournalFrictionExists :one
SELECT EXISTS (
	SELECT 1
	FROM context_zones
	WHERE zone = 'confirmed'
		AND entity_type = 'friction'
		AND entity_key = $1
);
