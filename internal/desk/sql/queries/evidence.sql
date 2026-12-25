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
