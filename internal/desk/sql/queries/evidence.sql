-- Queries from internal/desk/testguard.go, evidence.go, and result_risk.go

-- name: TestGuardGetActiveRunContext :one
SELECT u.plan_rev, p.request_id, i.repo, u.base_sha
FROM work_run u
JOIN item i USING (task_id)
JOIN current_plan p USING (task_id, plan_rev)
WHERE u.id = $1
  AND u.task_id = $2
  AND u.part = $3
  AND u.ended_at IS NULL
  AND p.verdict = 'approve';

-- name: TestGuardFindApprovedWaiver :one
SELECT g.letter_id, cr.change_text
FROM critical_gate g
JOIN critical_request cr ON cr.letter_id = g.letter_id
WHERE g.task_id = $1
  AND g.plan_rev = $2
  AND g.part = $3
  AND g.status = 'approved';

-- name: TestGuardInsertFailedOutcome :exec
INSERT INTO test_guard_outcome (
    task_id, plan_rev, part, run_id, request_id,
    code_sha, findings_digest, passed, waived_by_letter,
    findings, evidence_ref
) VALUES ($1, $2, $3, $4, NULL, $5, $6, false, NULL, $7::jsonb, $8);

-- name: TestGuardInsertAcceptedOutcome :exec
INSERT INTO test_guard_outcome (
    task_id, plan_rev, part, run_id, request_id,
    code_sha, findings_digest, passed, waived_by_letter,
    findings, evidence_ref
) VALUES (
    sqlc.arg(task_id)::uuid,
    sqlc.arg(plan_rev)::int,
    sqlc.arg(part)::text,
    sqlc.arg(run_id)::bigint,
    sqlc.arg(request_id)::bigint,
    sqlc.arg(code_sha)::text,
    sqlc.arg(findings_digest)::text,
    true,
    NULLIF(sqlc.arg(waived_by_letter)::bigint, 0),
    sqlc.arg(findings)::jsonb,
    sqlc.arg(evidence_ref)::text
);

-- name: EvidenceGetLatestRunTreeSHA :one
SELECT tree_sha
FROM run_check_outcome
WHERE run_id = $1 AND tree_sha <> ''
ORDER BY id DESC
LIMIT 1;

-- name: EvidenceInsertScenario :exec
INSERT INTO review_scenario_evidence (
    request_id, position, capability, requirement, scenario, required,
    requirement_version, c4_test, executed_test, status, code_sha, tree_sha, run_report
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: ResultRiskGetRunBaseScope :one
SELECT u.base_sha, b.paths
FROM work_run u
JOIN desk_scope b USING (task_id, plan_rev, part)
WHERE u.id = $1 AND u.task_id = $2 AND u.part = $3;

-- name: ResultRiskInsert :exec
INSERT INTO desk_result_risk (request_id, profile)
VALUES ($1, $2);

-- name: EvidenceHasEvaluatorRun :one
SELECT EXISTS (
    SELECT 1 FROM run_check_outcome
    WHERE run_id = $1 AND code_sha = $2 AND tree_sha = $3 AND evidence_ref = $4
      AND source = 'evaluate' AND passed AND exit_code = 0
);

-- name: CommitFactSheetInsert :exec
INSERT INTO desk_commit_fact_sheet (request_id, sheet)
VALUES ($1, sqlc.arg(sheet)::jsonb);

-- name: ReviewGitSnapshotInsert :exec
INSERT INTO review_request_git_snapshot (
    request_id, repo, base_sha, base_tree_sha, head_sha, tree_sha, file_blobs
) VALUES (
    $1, $2, $3, $4, $5, $6, sqlc.arg(file_blobs)::jsonb
);

-- name: ReviewGitSnapshotGet :one
SELECT request_id, repo, base_sha, base_tree_sha, head_sha, tree_sha, file_blobs
FROM review_request_git_snapshot
WHERE request_id = $1;

-- name: EvalListRunOutcomesByTree :many
SELECT
    id, check_key, source, code_sha, tree_sha, passed, exit_code,
    duration_ms, evidence_ref, command, facts_json, observed_at
FROM run_check_outcome
WHERE run_id = $1
  AND (sqlc.arg(tree_sha)::text = '' OR tree_sha = sqlc.arg(tree_sha)::text)
ORDER BY id ASC;

-- Read-only grounding queries for ADR-0063 Read-only Review Subthread.
-- By design these queries NEVER touch operator_hunk_note (2D IFC private wall).

-- name: ReviewSubthreadResolveTask :one
SELECT
    t.id::text AS task_id,
    COALESCE(i.number, 0)::integer AS number,
    t.title,
    i.repo,
    i.branch
FROM task t
JOIN item i ON i.task_id = t.id
WHERE (sqlc.arg(task_id)::text <> '' AND t.id = CASE WHEN sqlc.arg(task_id)::text ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN sqlc.arg(task_id)::text::uuid END)
   OR (sqlc.arg(task_number)::integer > 0 AND i.number = sqlc.arg(task_number)::integer)
LIMIT 1;

-- name: ReviewSubthreadGetRequestGrounding :one
SELECT
    r.id AS request_id,
    r.plan_rev,
    COALESCE(r.part, '')::text AS part,
    r.commits,
    COALESCE(sub.body, '')::text AS submit_body,
    COALESCE((
        SELECT string_agg(c.meaning, E'\n' ORDER BY pc.code)
        FROM part_criterion pc
        JOIN criterion c USING (task_id, code, revision)
        WHERE pc.task_id = r.task_id AND pc.plan_rev = r.plan_rev AND pc.part = r.part
    ), '')::text AS criterion_text,
    COALESCE(fs.sheet, '{}'::jsonb)::jsonb AS fact_sheet,
    COALESCE(gs.repo, '')::text AS snapshot_repo,
    COALESCE(gs.base_sha, '')::text AS snapshot_base_sha,
    COALESCE(gs.base_tree_sha, '')::text AS snapshot_base_tree_sha,
    COALESCE(gs.head_sha, '')::text AS snapshot_head_sha,
    COALESCE(gs.tree_sha, '')::text AS snapshot_tree_sha,
    COALESCE(gs.file_blobs, '{}'::jsonb)::jsonb AS snapshot_file_blobs,
    COALESCE(wr.id, 0)::bigint AS run_id,
    COALESCE(wr.base_sha, '')::text AS run_base_sha,
    COALESCE(wr.root, '')::text AS worktree_path,
    COALESCE(cd.id, 0)::bigint AS dispatch_id,
    COALESCE(rt.ledger, '{}'::jsonb)::jsonb AS ledger_json
FROM review_request r
LEFT JOIN submission sub ON sub.request_id = r.id
LEFT JOIN desk_commit_fact_sheet fs ON fs.request_id = r.id
LEFT JOIN review_request_git_snapshot gs ON gs.request_id = r.id
LEFT JOIN LATERAL (
    SELECT u.id, u.base_sha, u.root
    FROM work_run u
    WHERE u.request_id = r.id
       OR (u.task_id = r.task_id AND u.part = r.part)
    ORDER BY (u.request_id = r.id) DESC, u.id DESC
    LIMIT 1
) wr ON true
LEFT JOIN LATERAL (
    SELECT d.id
    FROM coordinator_dispatch d
    WHERE wr.id > 0 AND d.work_run_id = wr.id
    ORDER BY d.id DESC
    LIMIT 1
) cd ON true
LEFT JOIN LATERAL (
    SELECT t.ledger
    FROM run_telemetry t
    WHERE wr.id > 0 AND t.run_id = wr.id
    ORDER BY t.id DESC
    LIMIT 1
) rt ON true
WHERE r.task_id = sqlc.arg(task_id)::uuid
  AND r.part IS NOT NULL
  AND (sqlc.arg(request_id)::bigint = 0 OR r.id = sqlc.arg(request_id)::bigint)
  AND (sqlc.arg(part)::text = '' OR r.part = sqlc.arg(part)::text)
  AND (sqlc.arg(tree_sha)::text = '' OR gs.tree_sha = sqlc.arg(tree_sha)::text)
ORDER BY r.id DESC
LIMIT 1;

-- name: ReviewSubthreadGetCompareSnapshot :one
SELECT
    r.id AS request_id,
    COALESCE(gs.repo, '')::text AS repo,
    COALESCE(gs.base_sha, '')::text AS base_sha,
    COALESCE(gs.base_tree_sha, '')::text AS base_tree_sha,
    COALESCE(gs.head_sha, '')::text AS head_sha,
    COALESCE(gs.tree_sha, '')::text AS tree_sha,
    COALESCE(gs.file_blobs, '{}'::jsonb)::jsonb AS file_blobs
FROM review_request r
JOIN review_request_git_snapshot gs ON gs.request_id = r.id
WHERE r.task_id = sqlc.arg(task_id)::uuid
  AND r.part IS NOT NULL
  AND (
      (sqlc.arg(compare_request_id)::bigint > 0 AND r.id = sqlc.arg(compare_request_id)::bigint)
      OR (
          sqlc.arg(compare_request_id)::bigint = 0
          AND r.part = sqlc.arg(part)::text
          AND r.id < sqlc.arg(before_request_id)::bigint
      )
  )
ORDER BY r.id DESC
LIMIT 1;
