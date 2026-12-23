-- Evidence IDs are unique within each source. A null repository reads all bound
-- repositories in the selected project. The time window is half open.
-- name: RetrospectiveListEvidence :many
WITH scoped_tasks AS NOT MATERIALIZED (
    SELECT i.task_id, i.repo, p.repository_id, ('VRN-' || i.number::text)::text AS task_key
    FROM item i
    JOIN desk_project p ON p.repo = i.repo
    WHERE p.project_id = sqlc.arg(project_id)::uuid
      AND (sqlc.narg(repository_id)::uuid IS NULL OR p.repository_id = sqlc.narg(repository_id)::uuid)
), evidence AS (
    SELECT 'worker_telemetry'::text AS source, t.id, s.repository_id, s.task_id, s.task_key,
        COALESCE(w.part, t.part)::text AS part, COALESCE(w.id, 0)::bigint AS run_id,
        COALESCE(w.request_id, 0)::bigint AS request_id,
        COALESCE(t.ledger #>> '{episode_retrospective,head_sha}', r.commits ->> s.repo, '')::text AS commit_sha,
        ''::text AS tree_sha, t.created_at AS observed_at, t.telemetry_status AS outcome,
        COALESCE(t.ledger #> '{episode_retrospective,final_diff_files}', '[]'::jsonb)::jsonb AS paths,
        jsonb_build_object('dispatch_id', t.dispatch_id, 'episode',
            t.ledger -> 'episode_retrospective') AS details
    FROM run_telemetry t
    LEFT JOIN work_run w ON w.id = t.run_id
    JOIN scoped_tasks s ON s.task_id = w.task_id
        OR (t.run_id = 0 AND t.task_id IN (s.task_id::text, s.task_key))
    LEFT JOIN review_request r ON r.id = w.request_id
    WHERE t.actor_kind = 'worker'

    UNION ALL
    SELECT CASE WHEN c.check_key = 'arch_check' THEN 'arch_check' ELSE 'evaluate' END,
        c.id, s.repository_id, s.task_id, s.task_key, c.part, w.id, COALESCE(w.request_id, 0),
        c.code_sha, c.tree_sha, c.observed_at, CASE WHEN c.passed THEN 'passed' ELSE 'failed' END,
        '[]'::jsonb, jsonb_build_object('exit_code', c.exit_code, 'duration_ms', c.duration_ms)
    FROM run_check_outcome c
    JOIN work_run w ON w.id = c.run_id AND w.task_id = c.task_id
    JOIN scoped_tasks s ON s.task_id = w.task_id
    WHERE c.check_key = 'arch_check' OR (c.source = 'evaluate' AND NOT c.passed)

    UNION ALL
    -- Older evaluator clients recorded failed evaluations as harness log artifacts.
    SELECT 'evaluate_artifact', a.id, s.repository_id, s.task_id, s.task_key, w.part,
        w.id, COALESCE(w.request_id, 0), '', a.tree_sha, a.created_at, 'failed',
        '[]'::jsonb, '{}'::jsonb
    FROM review_artifacts a
    JOIN work_run w ON w.id = a.run_id
    JOIN scoped_tasks s ON s.task_id = w.task_id
    WHERE a.kind = 'command_log' AND a.provenance = 'harness_captured'
      AND a.caption LIKE 'evaluate FAIL: %'

    UNION ALL
    SELECT 'test_guard', g.id, s.repository_id, s.task_id, s.task_key, g.part,
        COALESCE(g.run_id, 0), COALESCE(g.request_id, w.request_id, 0), g.code_sha, '', g.observed_at,
        CASE WHEN g.waived_by_letter IS NOT NULL THEN 'waived' WHEN g.passed THEN 'passed' ELSE 'failed' END,
        COALESCE((SELECT jsonb_agg(DISTINCT f ->> 'file' ORDER BY f ->> 'file')
            FROM jsonb_array_elements(g.findings) f
            WHERE jsonb_typeof(f -> 'file') = 'string' AND btrim(f ->> 'file') <> ''), '[]'::jsonb),
        jsonb_build_object('findings_digest', g.findings_digest)
    FROM test_guard_outcome g
    JOIN scoped_tasks s ON s.task_id = g.task_id
    LEFT JOIN work_run w ON w.id = g.run_id AND w.task_id = s.task_id

    UNION ALL
    SELECT 'friction', f.id, s.repository_id, s.task_id, s.task_key,
        COALESCE(w.part, f.part_key), COALESCE(w.id, 0), COALESCE(w.request_id, 0),
        COALESCE(r.commits ->> s.repo, ''), '', f.created_at, f.category, '[]'::jsonb,
        jsonb_build_object('severity', f.severity, 'event_ids', f.corroborating_event_ids)
    FROM agent_friction_report f
    LEFT JOIN work_run w ON w.id = f.run_id
    JOIN scoped_tasks s ON s.task_id = w.task_id OR (f.run_id = 0 AND f.task_key = s.task_key)
    LEFT JOIN review_request r ON r.id = w.request_id
    WHERE f.corroboration_status = 'corroborated' AND f.category <> 'none'
      AND (f.project_key = '' OR EXISTS (
          SELECT 1 FROM desk_project p
          WHERE p.project_id = sqlc.arg(project_id)::uuid
            AND f.project_key IN (p.repo, p.project_id::text)
      ))

    UNION ALL
    SELECT 'operator_return', d.request_id, s.repository_id, s.task_id, s.task_key, COALESCE(r.part, ''),
        COALESCE(w.id, 0), r.id, COALESCE(r.commits ->> s.repo, ''), '', d.decided_at, 'return',
        '[]'::jsonb, '{}'::jsonb
    FROM decision d
    JOIN review_request r ON r.id = d.request_id
    JOIN scoped_tasks s ON s.task_id = r.task_id
    LEFT JOIN work_run w ON w.request_id = r.id
    LEFT JOIN actor a ON a.id = d.actor_id
    WHERE r.part IS NOT NULL AND d.verdict = 'return' AND (d.actor_id = 'local' OR a.kind = 'human')

    UNION ALL
    SELECT 'review_correction', c.id, s.repository_id, s.task_id, s.task_key, COALESCE(r.part, ''),
        COALESCE(w.id, 0), r.id, COALESCE(NULLIF(c.commit_sha, ''), r.commits ->> s.repo, ''),
        '', c.created_at, 'return', jsonb_build_array(c.file_path), jsonb_build_object('line', c.line_number)
    FROM review_diff_comment c
    JOIN decision d ON d.request_id = c.request_id
    JOIN review_request r ON r.id = c.request_id
    JOIN scoped_tasks s ON s.task_id = r.task_id
    LEFT JOIN work_run w ON w.request_id = r.id
    LEFT JOIN actor a ON a.id = d.actor_id
    WHERE r.part IS NOT NULL AND d.verdict = 'return' AND (d.actor_id = 'local' OR a.kind = 'human')
)
SELECT source, id, repository_id, task_id, task_key, part, run_id, request_id,
    commit_sha, tree_sha, observed_at, outcome, paths, details
FROM evidence
WHERE observed_at >= sqlc.arg(since)::timestamptz AND observed_at < sqlc.arg(until)::timestamptz
  AND (sqlc.arg(source_filter)::text = '' OR source = sqlc.arg(source_filter)::text)
ORDER BY observed_at DESC, source, id DESC
LIMIT LEAST(GREATEST(sqlc.arg(row_limit)::integer, 0), 250);

-- A re-observation of the same evidence keeps its prior observation time.
-- Returning from the conflict branch also works when another transaction just inserted the row.
-- name: RetrospectiveUpsertCandidate :one
INSERT INTO coordinator_journal (
    kind, author_role, epistemic_class, retrospective_project_id, retrospective_repository_id,
    retrospective_key, retrospective_score, retrospective_observed_at, source_inputs_digest,
    title, body_markdown, facts_json, refs_json, paths_json, commit_sha
)
SELECT 'chronicle_note', 'chief', 'agent_hypothesis', sqlc.arg(project_id)::uuid, sqlc.arg(repository_id)::uuid,
    sqlc.arg(candidate_key)::text, sqlc.arg(score)::integer, sqlc.arg(observed_at)::timestamptz,
    sqlc.arg(evidence_digest)::text, sqlc.arg(title)::text, sqlc.arg(body_markdown)::text,
    sqlc.arg(facts)::jsonb, sqlc.arg(refs)::jsonb, sqlc.arg(paths)::jsonb, sqlc.arg(commit_sha)::text
WHERE EXISTS (
    SELECT 1 FROM desk_project p
    WHERE p.project_id = sqlc.arg(project_id)::uuid AND p.repository_id = sqlc.arg(repository_id)::uuid
)
ON CONFLICT ON CONSTRAINT coordinator_journal_retrospective_key DO UPDATE SET
    retrospective_score = EXCLUDED.retrospective_score,
    retrospective_observed_at = CASE
        WHEN coordinator_journal.source_inputs_digest = EXCLUDED.source_inputs_digest
            THEN coordinator_journal.retrospective_observed_at
        ELSE EXCLUDED.retrospective_observed_at
    END,
    source_inputs_digest = EXCLUDED.source_inputs_digest,
    title = EXCLUDED.title,
    body_markdown = EXCLUDED.body_markdown,
    facts_json = EXCLUDED.facts_json,
    refs_json = EXCLUDED.refs_json,
    paths_json = EXCLUDED.paths_json,
    commit_sha = EXCLUDED.commit_sha,
    updated_at = CASE WHEN (
        coordinator_journal.source_inputs_digest, coordinator_journal.retrospective_score,
        coordinator_journal.title, coordinator_journal.body_markdown, coordinator_journal.facts_json,
        coordinator_journal.refs_json, coordinator_journal.paths_json, coordinator_journal.commit_sha
    ) IS DISTINCT FROM (
        EXCLUDED.source_inputs_digest, EXCLUDED.retrospective_score, EXCLUDED.title, EXCLUDED.body_markdown,
        EXCLUDED.facts_json, EXCLUDED.refs_json, EXCLUDED.paths_json, EXCLUDED.commit_sha
    ) THEN clock_timestamp() ELSE coordinator_journal.updated_at END
RETURNING id, retrospective_observed_at::timestamptz AS observed_at;

-- name: RetrospectiveListRankedCandidates :many
SELECT id, COALESCE(retrospective_key, '')::text AS candidate_key,
    COALESCE(retrospective_score, 0)::integer AS score,
    retrospective_observed_at::timestamptz AS observed_at, source_inputs_digest,
    title, body_markdown, facts_json, refs_json, paths_json, commit_sha
FROM coordinator_journal
WHERE retrospective_project_id = sqlc.arg(project_id)::uuid
  AND retrospective_repository_id = sqlc.arg(repository_id)::uuid
  AND retrospective_key IS NOT NULL
  AND retrospective_observed_at >= sqlc.arg(since)::timestamptz
  AND retrospective_observed_at < sqlc.arg(until)::timestamptz
ORDER BY retrospective_score DESC, retrospective_observed_at DESC, id
LIMIT LEAST(GREATEST(sqlc.arg(row_limit)::integer, 0), 250);
