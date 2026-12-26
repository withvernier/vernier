-- Queries from internal/desk/work.go and internal/desk/decisions.go

-- name: WorkInsertTask :one
INSERT INTO task (id, parent_id, kind, title, owner_id, proposal_id)
VALUES (
    gen_random_uuid(),
    NULLIF(sqlc.arg(parent_id)::text, '')::uuid,
    sqlc.arg(kind)::text,
    sqlc.arg(title)::text,
    COALESCE(NULLIF(sqlc.arg(owner_id)::text, ''), 'local'),
    NULLIF(sqlc.arg(proposal_id)::text, '')
)
RETURNING id::text AS id;

-- name: WorkInsertItem :exec
INSERT INTO item (task_id, repo, branch)
VALUES ($1, $2, $3);

-- name: WorkGetApprovedPartForSubmit :one
SELECT p.plan_rev, i.repo, o.bundle, pp.required_checks
FROM current_plan p
JOIN item i USING (task_id)
JOIN current_part a USING (task_id, plan_rev)
JOIN plan_part pp USING (task_id, plan_rev, part)
LEFT JOIN desk_openspec o ON o.request_id = p.request_id
WHERE p.task_id = $1
  AND p.verdict = 'approve'
  AND a.part = $2;

-- name: WorkInsertResultReviewRequest :one
INSERT INTO review_request (task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits)
VALUES (
    $1,
    $2,
    $3,
    COALESCE(NULLIF(sqlc.arg(reviewer)::text, ''), 'local'),
    COALESCE(NULLIF(sqlc.arg(requested_by)::text, ''), 'local'),
    $4,
    $5
)
RETURNING id;

-- name: WorkInsertSubmission :exec
INSERT INTO submission (request_id, body)
VALUES ($1, $2);

-- name: WorkInsertDecision :exec
INSERT INTO decision (request_id, actor_id, verdict, reason)
VALUES ($1, COALESCE(NULLIF(sqlc.arg(actor_id)::text, ''), 'local'), $2, $3);

-- name: WorkListMergeDueItems :many
SELECT p.request_id, i.repo, (p.commits ->> i.repo)::text AS sha
FROM part_progress p
JOIN item i USING (task_id)
JOIN work_progress w USING (task_id)
JOIN task t ON t.id = p.task_id AND t.closed_status IS NULL
WHERE p.task_id = $1 AND w.state = 'merge_due'
  AND cardinality(p.repos_due) > 0;

-- name: WorkInsertGitProof :exec
INSERT INTO git_proof (request_id, repo, branch, reviewed_commit, observed_head, evidence_ref)
VALUES ($1, $2, $3, $4, $5, 'git merge-base --is-ancestor');

-- name: DecisionsCountEligibleParts :one
SELECT count(*) AS eligible
FROM inbox i
WHERE i.task_id = sqlc.arg(task_id)::uuid
  AND i.id = ANY(sqlc.arg(request_ids)::bigint[])
  AND i.part IS NOT NULL
  AND (i.reviewer IN ('local', '*') OR i.reviewer = COALESCE(NULLIF(sqlc.arg(actor_id)::text, ''), 'local'))
  AND NOT EXISTS (
      SELECT 1 FROM jira_comment j WHERE j.request_id = i.id
  );

-- name: WorkHasTaskAuthority :one
SELECT (
    (
        sqlc.arg(owner_id)::text = 'local'
        OR EXISTS (
            SELECT 1 FROM project_member pm
            JOIN actor a ON a.id = pm.actor_id
            WHERE pm.actor_id = sqlc.arg(owner_id)::text
              AND a.disabled_at IS NULL
        )
    )
    AND (
        sqlc.arg(reviewer)::text IN ('local', '*')
        OR EXISTS (
            SELECT 1 FROM project_member pm
            JOIN actor a ON a.id = pm.actor_id
            WHERE pm.actor_id = sqlc.arg(reviewer)::text
              AND pm.role IN ('admin', 'maintainer')
              AND a.disabled_at IS NULL
        )
    )
)::boolean AS allowed;

-- name: GetLetterDraftByID :one
SELECT
    l.id,
    l.body,
    l.private,
    (m.account = 'maildir')::boolean AS imported,
    (mp.message_id IS NOT NULL)::boolean AS has_provenance,
    COALESCE(mp.channel, '')::text AS channel,
    COALESCE(mp.sender_kind, '')::text AS sender_kind,
    COALESCE(mp.integrity, '')::text AS integrity,
    COALESCE(mp.confidentiality, '')::text AS confidentiality
FROM letter l
JOIN message m ON m.id = l.id
LEFT JOIN message_provenance mp ON mp.message_id = l.id
WHERE l.id = $1;

-- name: WorkListTaskReviewHistorySummary :many
SELECT
    r.id,
    COALESCE(r.part, '')::text AS part_key,
    r.artifact_ref,
    COALESCE(s.body, '')::text AS body
FROM review_request r
LEFT JOIN submission s ON s.request_id = r.id
WHERE r.task_id = $1
ORDER BY r.id DESC;

-- name: DecisionsGetBatchSnapshot :one
WITH target_tasks AS (
    SELECT DISTINCT r.task_id
    FROM review_request r
    WHERE r.id = ANY(sqlc.arg(request_ids)::bigint[])
)
SELECT jsonb_build_object(
    'tasks', COALESCE((
        SELECT jsonb_agg(to_jsonb(x) ORDER BY x.number) FROM (
            SELECT
                t.id,
                i.number,
                i.repo,
                COALESCE(t.closed_status, w.state) AS state,
                t.closed_status,
                p.plan_rev AS plan,
                p.request_id AS request,
                (SELECT jsonb_agg(jsonb_build_object(
                    'key', pc.part,
                    'paths', scope.paths,
                    'critical', CASE WHEN g.letter_id IS NOT NULL AND a.state <> 'accepted' AND p.verdict = 'approve'
                        THEN jsonb_build_object('letter', g.letter_id, 'status', g.status) END,
                    'state', a.state,
                    'request', a.request_id
                ) ORDER BY substring(pc.part, 2)::int)
                 FROM part_criterion pc
                 LEFT JOIN desk_scope scope ON (scope.task_id, scope.plan_rev, scope.part) = (pc.task_id, pc.plan_rev, pc.part)
                 LEFT JOIN part_progress a ON a.task_id = pc.task_id AND a.part = pc.part
                 LEFT JOIN critical_gate g ON g.task_id = pc.task_id AND g.part = pc.part
                 WHERE pc.task_id = t.id AND pc.plan_rev = p.plan_rev) AS parts,
                (SELECT jsonb_agg(jsonb_build_object(
                    'id', r.id,
                    'plan', r.plan_rev,
                    'key', r.part,
                    'publication', (SELECT jsonb_build_object('issue', j.issue, 'body', j.body, 'server', j.server, 'status', j.status, 'comment', j.comment_id) FROM jira_comment j WHERE j.request_id = r.id),
                    'result_risk', (SELECT profile FROM desk_result_risk WHERE request_id = r.id),
                    'body', CASE WHEN r.part IS NULL THEN s.body ELSE '' END,
                    'commits', r.commits,
                    'decision', dd.verdict
                ) ORDER BY r.id DESC)
                 FROM review_request r
                 LEFT JOIN decision dd ON r.id = dd.request_id
                 LEFT JOIN submission s ON s.request_id = r.id
                 WHERE r.task_id = t.id) AS history
            FROM task t
            JOIN target_tasks tt ON tt.task_id = t.id
            JOIN item i ON i.task_id = t.id
            LEFT JOIN work_progress w ON w.task_id = t.id
            LEFT JOIN current_plan p ON p.task_id = t.id
        ) x
    ), '[]'::jsonb),
    'letters', COALESCE((
        SELECT jsonb_agg(jsonb_build_object(
            'id', h.letter_id,
            'critical', jsonb_build_object('part', h.part, 'plan', h.plan_rev)
        ) ORDER BY h.letter_id DESC)
        FROM critical_history h
        WHERE h.letter_id = ANY(sqlc.arg(request_ids)::bigint[])
    ), '[]'::jsonb)
)::jsonb AS snapshot;

-- name: MailGetTaskDetailJSON :one
SELECT
    (SELECT rev FROM desk_meta)::bigint AS rev,
    to_jsonb(x)::jsonb AS task
FROM (
    SELECT
        t.id, t.title, t.kind, t.parent_id AS parent, i.number, i.repo, i.branch, i.updated_rev,
        (SELECT jsonb_agg(jsonb_build_object(
            'id', u.id, 'part', u.part, 'plan', u.plan_rev, 'root', u.root, 'branch', u.branch, 'base', u.base_sha, 'holder', u.holder,
            'session_mode', u.session_mode, 'wave_id', u.wave_id, 'parent_run_id', u.parent_run_id,
            'tainted', u.tainted, 'taint_source', u.taint_source, 'tainted_at', u.tainted_at, 'taint_endorsed_at', u.taint_endorsed_at, 'taint_endorsed_by', u.taint_endorsed_by, 'hold_active', u.hold_active, 'hold_actor_id', NULLIF(u.hold_actor_id, ''), 'hold_reason', NULLIF(u.hold_reason, ''), 'hold_entered_at', u.hold_entered_at, 'hold_checkpoint_tree_sha', NULLIF(u.hold_checkpoint_tree_sha, ''), 'hold_last_released_at', u.hold_last_released_at, 'hold_last_released_by', NULLIF(u.hold_last_released_by, ''), 'hold_last_released_tree_sha', NULLIF(u.hold_last_released_tree_sha, ''), 'hold_last_changed_files', CASE WHEN jsonb_array_length(u.hold_last_changed_files) > 0 THEN u.hold_last_changed_files END, 'hold_last_origin', NULLIF(u.hold_last_origin, ''), 'hold_last_actor_kind', NULLIF(u.hold_last_actor_kind, ''), 'hold_last_a0_invalidated', u.hold_last_a0_invalidated,
            'test_guard', (SELECT jsonb_build_object(
                'passed', tg.passed, 'code_sha', tg.code_sha, 'findings_digest', tg.findings_digest,
                'findings', tg.findings, 'waived_by_letter', tg.waived_by_letter, 'observed_at', tg.observed_at)
                FROM test_guard_outcome tg WHERE tg.run_id = u.id ORDER BY tg.id DESC LIMIT 1),
            'check_outcomes', (SELECT jsonb_agg(jsonb_build_object(
                'id', o.id, 'check_key', o.check_key, 'source', o.source, 'code_sha', o.code_sha,
                'passed', o.passed, 'exit_code', o.exit_code, 'duration_ms', o.duration_ms,
                'evidence_ref', o.evidence_ref, 'output_excerpt', o.output_excerpt, 'observed_at', o.observed_at)
                ORDER BY o.check_key)
                FROM (SELECT DISTINCT ON (check_key) * FROM run_check_outcome
                      WHERE run_id = u.id ORDER BY check_key, id DESC) o)
        ) ORDER BY u.id)
         FROM work_run u WHERE u.task_id = t.id AND u.ended_at IS NULL) AS runs,
        (SELECT jsonb_agg(jsonb_build_object(
            'id', h.id, 'run', h.run_id, 'part', h.part, 'plan', h.plan_rev, 'from', h.from_holder, 'to', h.to_holder, 'status', h.status, 'summary', h.summary, 'created_at', h.created_at)
            ORDER BY h.id)
         FROM run_handoff h JOIN work_run u ON u.id = h.run_id WHERE h.task_id = t.id AND h.status = 'pending' AND u.ended_at IS NULL) AS handoffs,
        COALESCE(t.closed_status, w.state) AS state,
        t.closed_status,
        t.closed_reason,
        COALESCE((SELECT 'VRN-' || si.number FROM item si WHERE si.task_id = CASE WHEN t.superseded_by_task ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN t.superseded_by_task::uuid END), t.superseded_by_task) AS superseded_by,
        t.closed_at,
        p.plan_rev AS plan, p.request_id AS request, p.verdict,
        (SELECT jsonb_agg(jsonb_build_object(
            'key', pc.part, 'text', c.meaning, 'source', c.source_version_id,
            'paths', scope.paths, 'previousPaths', prior_scope.paths,
            'depends', (plan_sub.body::jsonb -> (substring(pc.part, 2)::int - 1)) -> 'Depends',
            'required_checks', CASE WHEN cardinality(pp.required_checks) > 0 THEN to_jsonb(pp.required_checks) END,
            'version', c.revision, 'previous', pr.meaning, 'previousSource', pr.source_version_id,
            'critical', CASE WHEN g.letter_id IS NOT NULL AND a.state <> 'accepted' AND p.verdict = 'approve'
                THEN jsonb_build_object('letter', g.letter_id, 'status', g.status) END,
            'state', a.state, 'request', a.request_id, 'body', sub.body, 'commits', a.commits,
            'reason', d.reason, 'due', a.repos_due,
            'checks_due', CASE WHEN cardinality(a.checks_due) > 0 THEN to_jsonb(a.checks_due) END,
            'diff_comments', (SELECT jsonb_agg(jsonb_build_object(
                'id', dc.id, 'file_path', dc.file_path, 'line_number', dc.line_number,
                'line_key', dc.line_key, 'commit_sha', dc.commit_sha, 'body', dc.body,
                'author', dc.author, 'actor_id', dca.id,
                'actor_name', COALESCE(NULLIF(dca.display_name, ''), dc.author),
                'created_at', dc.created_at) ORDER BY dc.id)
                FROM review_diff_comment dc
                LEFT JOIN actor dca ON dca.id = dc.author
                WHERE dc.request_id = a.request_id),
            'inputs', (SELECT jsonb_agg(jsonb_build_object(
                'task_id', pi.input_task_id, 'task', 'VRN-' || ii.number, 'title', it.title, 'part', pi.input_part,
                'request_id', aiv.request_id, 'version', aiv.version, 'criterion_rev', aiv.criterion_rev, 'artifact_ref', aiv.artifact_ref)
                ORDER BY pi.input_task_id, pi.input_part)
                FROM plan_input pi JOIN task it ON it.id = pi.input_task_id JOIN item ii ON ii.task_id = pi.input_task_id
                LEFT JOIN accepted_input_version aiv ON aiv.task_id = pi.input_task_id AND aiv.part = pi.input_part
                WHERE pi.task_id = pc.task_id AND pi.plan_rev = pc.plan_rev AND pi.part = pc.part),
            'input_check', (SELECT jsonb_build_object(
                'id', ic.id, 'plan', ic.plan_rev, 'part', ic.part, 'digest', ic.input_set_digest,
                'status', ic.status, 'is_latest', ic.is_latest, 'opened_at', ic.opened_at,
                'passed', ic.passed, 'evidence', ic.evidence_ref, 'actor', ic.actor_id,
                'observed_at', ic.observed_at, 'inputs', ic.inputs)
                FROM input_check_view ic
                WHERE ic.task_id = pc.task_id AND ic.plan_rev = pc.plan_rev AND ic.part = pc.part AND ic.is_latest
                ORDER BY ic.id DESC LIMIT 1),
            'test_guard', (SELECT jsonb_build_object(
                'id', tg.id, 'run', tg.run_id, 'request', tg.request_id,
                'passed', tg.passed, 'code_sha', tg.code_sha,
                'findings_digest', tg.findings_digest, 'findings', tg.findings,
                'waived_by_letter', tg.waived_by_letter, 'evidence', tg.evidence_ref,
                'observed_at', tg.observed_at)
                FROM test_guard_outcome tg
                WHERE tg.task_id = pc.task_id AND tg.plan_rev = pc.plan_rev AND tg.part = pc.part
                ORDER BY tg.id DESC LIMIT 1),
            'check_outcomes', (SELECT jsonb_agg(jsonb_build_object(
                'id', o.id, 'run', o.run_id, 'check_key', o.check_key, 'source', o.source, 'code_sha', o.code_sha,
                'passed', o.passed, 'exit_code', o.exit_code, 'duration_ms', o.duration_ms,
                'evidence_ref', o.evidence_ref, 'output_excerpt', o.output_excerpt, 'observed_at', o.observed_at)
                ORDER BY o.check_key)
                FROM (SELECT DISTINCT ON (check_key) * FROM run_check_outcome
                      WHERE task_id = pc.task_id AND plan_rev = pc.plan_rev AND part = pc.part
                      ORDER BY check_key, id DESC) o))
            || COALESCE((SELECT jsonb_build_object('fact_sheet', fs.sheet) FROM desk_commit_fact_sheet fs WHERE fs.request_id = a.request_id), '{}'::jsonb)
            || COALESCE((SELECT jsonb_build_object('git_snapshot', jsonb_build_object(
                 'repo', gs.repo, 'base_sha', gs.base_sha, 'base_tree_sha', gs.base_tree_sha,
                 'head_sha', gs.head_sha, 'tree_sha', gs.tree_sha, 'file_blobs', gs.file_blobs))
               FROM review_request_git_snapshot gs WHERE gs.request_id = a.request_id), '{}'::jsonb)
         ORDER BY substring(pc.part, 2)::int)
         FROM part_criterion pc JOIN criterion c USING (task_id, code, revision)
         JOIN plan_part pp ON (pp.task_id, pp.plan_rev, pp.part) = (pc.task_id, pc.plan_rev, pc.part)
         LEFT JOIN submission plan_sub ON plan_sub.request_id = p.request_id
         LEFT JOIN desk_scope scope ON (scope.task_id, scope.plan_rev, scope.part) = (pc.task_id, pc.plan_rev, pc.part)
         LEFT JOIN desk_scope prior_scope ON (prior_scope.task_id, prior_scope.plan_rev, prior_scope.part) = (pc.task_id, pc.plan_rev - 1, pc.part)
         LEFT JOIN part_criterion prior ON prior.task_id = pc.task_id AND prior.plan_rev = pc.plan_rev - 1
               AND prior.part = pc.part AND prior.code = pc.code
         LEFT JOIN criterion pr ON pr.task_id = prior.task_id AND pr.code = prior.code AND pr.revision = prior.revision
         LEFT JOIN part_progress a ON a.task_id = pc.task_id AND a.part = pc.part
         LEFT JOIN critical_gate g ON g.task_id = pc.task_id AND g.part = pc.part
         LEFT JOIN submission sub ON sub.request_id = a.request_id
         LEFT JOIN decision d ON d.request_id = a.request_id
         WHERE pc.task_id = t.id AND pc.plan_rev = p.plan_rev) AS parts,
        (SELECT jsonb_agg(jsonb_build_object(
            'id', ic.id, 'plan', ic.plan_rev, 'part', ic.part, 'digest', ic.input_set_digest,
            'status', ic.status, 'is_latest', ic.is_latest, 'opened_at', ic.opened_at,
            'passed', ic.passed, 'evidence', ic.evidence_ref, 'actor', ic.actor_id,
            'observed_at', ic.observed_at, 'inputs', ic.inputs) ORDER BY ic.id DESC)
         FROM input_check_view ic WHERE ic.task_id = t.id) AS input_checks,
        (SELECT jsonb_agg(jsonb_build_object(
            'id', r.id, 'plan', r.plan_rev, 'key', r.part,
            'spec', (SELECT body FROM desk_spec WHERE request_id = r.id),
            'files', (SELECT jsonb_agg(jsonb_build_object('name', name, 'digest', digest) ORDER BY name) FROM desk_pdf WHERE request_id = r.id),
            'publication', (SELECT jsonb_build_object('issue', j.issue, 'body', j.body, 'server', j.server, 'status', j.status, 'comment', j.comment_id) FROM jira_comment j WHERE j.request_id = r.id),
            'result_risk', (SELECT profile FROM desk_result_risk WHERE request_id = r.id),
            'ref', r.artifact_ref, 'body', s.body, 'commits', r.commits, 'at', r.requested_at,
            'decision', dd.verdict, 'reason', dd.reason, 'when', dd.decided_at,
            'actor_id', dd.actor_id, 'actor_name', COALESCE(NULLIF(da.display_name, ''), dd.actor_id),
            'checkout', (SELECT jsonb_build_object('branch', u.branch, 'base', u.base_sha, 'run', u.id, 'holder', u.holder) FROM work_run u WHERE u.request_id = r.id),
            'proof', (SELECT observed_head FROM git_proof WHERE request_id = r.id LIMIT 1))
            || COALESCE((SELECT jsonb_build_object('openspec', bundle) FROM desk_openspec WHERE request_id = r.id), '{}'::jsonb)
            || COALESCE((SELECT jsonb_build_object('evidence', jsonb_agg(jsonb_build_object(
                 'capability', e.capability, 'requirement', e.requirement, 'scenario', e.scenario,
                 'required', e.required, 'requirement_version', e.requirement_version,
                 'c4_test', e.c4_test, 'test', e.executed_test, 'status', e.status,
                 'sha', e.code_sha, 'tree_sha', e.tree_sha, 'report', e.run_report
               ) ORDER BY e.position, e.id))
               FROM review_scenario_evidence e WHERE e.request_id = r.id HAVING count(*) > 0), '{}'::jsonb)
            || COALESCE((SELECT jsonb_build_object('diff_comments', jsonb_agg(jsonb_build_object(
                 'id', dc.id, 'file_path', dc.file_path, 'line_number', dc.line_number,
                 'line_key', dc.line_key, 'commit_sha', dc.commit_sha, 'body', dc.body,
                 'author', dc.author, 'actor_id', dca.id,
                 'actor_name', COALESCE(NULLIF(dca.display_name, ''), dc.author),
                 'created_at', dc.created_at
               ) ORDER BY dc.id))
               FROM review_diff_comment dc LEFT JOIN actor dca ON dca.id = dc.author WHERE dc.request_id = r.id HAVING count(*) > 0), '{}'::jsonb)
            || COALESCE((SELECT jsonb_build_object('fact_sheet', fs.sheet) FROM desk_commit_fact_sheet fs WHERE fs.request_id = r.id), '{}'::jsonb)
            || COALESCE((SELECT jsonb_build_object('git_snapshot', jsonb_build_object(
                 'repo', gs.repo, 'base_sha', gs.base_sha, 'base_tree_sha', gs.base_tree_sha,
                 'head_sha', gs.head_sha, 'tree_sha', gs.tree_sha, 'file_blobs', gs.file_blobs))
               FROM review_request_git_snapshot gs WHERE gs.request_id = r.id), '{}'::jsonb)
            ORDER BY r.id DESC)
         FROM review_request r LEFT JOIN decision dd ON r.id = dd.request_id
         LEFT JOIN actor da ON da.id = dd.actor_id
         LEFT JOIN submission s ON s.request_id = r.id WHERE r.task_id = t.id) AS history
    FROM task t
    JOIN item i ON i.task_id = t.id
    LEFT JOIN work_progress w ON w.task_id = t.id
    LEFT JOIN current_plan p ON p.task_id = t.id
    WHERE (sqlc.arg(task_id)::text <> '' AND i.task_id = CASE WHEN sqlc.arg(task_id)::text ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN sqlc.arg(task_id)::text::uuid END)
       OR (sqlc.arg(task_number)::int > 0 AND i.number = sqlc.arg(task_number)::int)
    LIMIT 1
) x;

-- name: MailGetLetterDetailJSON :one
WITH legacy_sync AS (
    SELECT m.thread_key, mt.task_id,
           first_value(m.thread_key) OVER (PARTITION BY mt.task_id, l.title, l.body ORDER BY m.id) AS canonical
    FROM message m JOIN letter l ON l.id = m.id JOIN message_task mt ON mt.message_id = m.id
    WHERE m.account = 'local' AND l.status = 'linked' AND NOT l.private AND l.sender = 'Вы'
      AND NOT EXISTS (SELECT FROM reply r WHERE r.letter_id = l.id)
      AND ((l.title LIKE 'Актуализировать ветку % для слияния в %'
            AND l.body LIKE 'Требуется актуализировать ветку для слияния в %'
            AND l.body LIKE '%- Задача: %' AND l.body LIKE '%- Ветка: %')
        OR (l.title LIKE 'Синхронизация ветки % с %'
            AND l.body LIKE 'Требуется синхронизировать ветку % с целевой веткой %'
            AND l.body LIKE '%vrn-agent merge-sync --continue%'))
      AND NOT EXISTS (SELECT FROM message peer JOIN letter pl ON pl.id = peer.id
                      WHERE peer.thread_key = m.thread_key AND pl.private)
)
SELECT
    (SELECT rev FROM desk_meta)::bigint AS rev,
    to_jsonb(x)::jsonb AS letter
FROM (
    SELECT
        l.*,
        (m.account = 'maildir') AS imported,
        mt.task_id AS task,
        COALESCE(ls.canonical, m.thread_key) AS thread,
        m.external_id AS external,
        r.parent_id AS parent,
        q.options, q.answer, q.answered_at, q.recommended_option, q.recommend_reason, q.answered_by,
        (SELECT jsonb_agg(jsonb_build_object(
            'task', qi.task_id, 'option', qi.option_value, 'reason', qi.reason)
            ORDER BY qi.task_id, qi.option_value)
         FROM question_impact qi WHERE qi.letter_id = l.id) AS impacts,
        CASE WHEN h.letter_id IS NOT NULL THEN jsonb_build_object(
            'part', h.part, 'plan', h.plan_rev, 'before', h.baseline, 'change', h.change_text,
            'allowed', h.allowed, 'verdict', h.verdict, 'reason', h.reason, 'page_sha256', h.page_sha256,
            'actor', h.actor_id, 'decided_at', h.decided_at) END AS critical,
        CASE WHEN lc.letter_id IS NOT NULL THEN jsonb_build_object(
            'part', lc.part, 'plan', lc.plan_rev, 'plan_request', lc.plan_request_id,
            'version', lc.criterion_rev, 'current_version', cur_pc.revision, 'current_plan', current.plan_rev,
            'status', CASE WHEN cur_pc.revision = lc.criterion_rev THEN 'current' ELSE 'changed' END) END AS criterion,
        CASE WHEN mp.message_id IS NOT NULL THEN jsonb_build_object(
            'channel', mp.channel, 'sender_kind', mp.sender_kind,
            'ingress_principal_id', mp.ingress_principal_id, 'author_principal_id', mp.author_principal_id,
            'integrity', mp.integrity, 'confidentiality', mp.confidentiality,
            'sanitized_blob_sha256', mp.sanitized_blob_sha256, 'original_sha256', mp.original_sha256,
            'audit_findings', mp.audit_findings, 'suggested_task_id', mp.suggested_task_id,
            'received_at', mp.received_at) END AS provenance,
        COALESCE(h.obsolete, q.letter_id IS NOT NULL AND q.answer IS NULL AND q.plan_rev IS DISTINCT FROM COALESCE(current.plan_rev, 0)) AS obsolete
    FROM letter l
    JOIN message m ON m.id = l.id
    LEFT JOIN message_task mt ON mt.message_id = l.id
    LEFT JOIN message_provenance mp ON mp.message_id = l.id
    LEFT JOIN legacy_sync ls ON ls.thread_key = m.thread_key AND ls.task_id = mt.task_id
    LEFT JOIN reply r ON r.letter_id = l.id
    LEFT JOIN question q ON q.letter_id = l.id
    LEFT JOIN critical_history h ON h.letter_id = l.id
    LEFT JOIN current_plan current ON current.task_id = mt.task_id
    LEFT JOIN letter_criterion lc ON lc.letter_id = l.id
    LEFT JOIN part_criterion cur_pc ON cur_pc.task_id = lc.task_id AND cur_pc.plan_rev = current.plan_rev AND cur_pc.part = lc.part AND cur_pc.code = lc.code
    WHERE l.id = $1
    LIMIT 1
) x;

-- name: MailGetReviewDetailJSON :one
SELECT
    (SELECT rev FROM desk_meta)::bigint AS rev,
    r.task_id::text AS task_id,
    i.number AS task_number,
    (jsonb_build_object(
        'id', r.id, 'plan', r.plan_rev, 'key', r.part,
        'spec', (SELECT body FROM desk_spec WHERE request_id = r.id),
        'files', (SELECT jsonb_agg(jsonb_build_object('name', name, 'digest', digest) ORDER BY name) FROM desk_pdf WHERE request_id = r.id),
        'publication', (SELECT jsonb_build_object('issue', j.issue, 'body', j.body, 'server', j.server, 'status', j.status, 'comment', j.comment_id) FROM jira_comment j WHERE j.request_id = r.id),
        'result_risk', (SELECT profile FROM desk_result_risk WHERE request_id = r.id),
        'ref', r.artifact_ref, 'body', s.body, 'commits', r.commits, 'at', r.requested_at,
        'decision', dd.verdict, 'reason', dd.reason, 'when', dd.decided_at,
        'actor_id', dd.actor_id, 'actor_name', COALESCE(NULLIF(da.display_name, ''), dd.actor_id),
        'checkout', (SELECT jsonb_build_object('branch', u.branch, 'base', u.base_sha, 'run', u.id, 'holder', u.holder) FROM work_run u WHERE u.request_id = r.id),
        'proof', (SELECT observed_head FROM git_proof WHERE request_id = r.id LIMIT 1))
        || COALESCE((SELECT jsonb_build_object('openspec', bundle) FROM desk_openspec WHERE request_id = r.id), '{}'::jsonb)
        || COALESCE((SELECT jsonb_build_object('evidence', jsonb_agg(jsonb_build_object(
             'capability', e.capability, 'requirement', e.requirement, 'scenario', e.scenario,
             'required', e.required, 'requirement_version', e.requirement_version,
             'c4_test', e.c4_test, 'test', e.executed_test, 'status', e.status,
             'sha', e.code_sha, 'tree_sha', e.tree_sha, 'report', e.run_report
           ) ORDER BY e.position, e.id))
           FROM review_scenario_evidence e WHERE e.request_id = r.id HAVING count(*) > 0), '{}'::jsonb)
        || COALESCE((SELECT jsonb_build_object('diff_comments', jsonb_agg(jsonb_build_object(
             'id', dc.id, 'file_path', dc.file_path, 'line_number', dc.line_number,
             'line_key', dc.line_key, 'commit_sha', dc.commit_sha, 'body', dc.body,
             'author', dc.author, 'actor_id', dca.id,
             'actor_name', COALESCE(NULLIF(dca.display_name, ''), dc.author),
             'created_at', dc.created_at
           ) ORDER BY dc.id))
           FROM review_diff_comment dc LEFT JOIN actor dca ON dca.id = dc.author WHERE dc.request_id = r.id HAVING count(*) > 0), '{}'::jsonb)
        || COALESCE((SELECT jsonb_build_object('fact_sheet', fs.sheet) FROM desk_commit_fact_sheet fs WHERE fs.request_id = r.id), '{}'::jsonb)
        || COALESCE((SELECT jsonb_build_object('git_snapshot', jsonb_build_object(
             'repo', gs.repo, 'base_sha', gs.base_sha, 'base_tree_sha', gs.base_tree_sha,
             'head_sha', gs.head_sha, 'tree_sha', gs.tree_sha, 'file_blobs', gs.file_blobs))
           FROM review_request_git_snapshot gs WHERE gs.request_id = r.id), '{}'::jsonb)
    )::jsonb AS review
FROM review_request r
JOIN item i ON i.task_id = r.task_id
LEFT JOIN decision dd ON r.id = dd.request_id
LEFT JOIN actor da ON da.id = dd.actor_id
LEFT JOIN submission s ON s.request_id = r.id
WHERE r.id = $1
LIMIT 1;
