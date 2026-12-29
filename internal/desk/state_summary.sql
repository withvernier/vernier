-- name: GetDeskStateSummaryJSON :one
WITH open_tasks_base AS (
  SELECT t.id, t.title, t.kind, t.parent_id, i.number, i.repo, i.branch, i.updated_rev,
         t.closed_status, t.closed_reason, t.superseded_by_task, t.closed_at
  FROM task t
  JOIN item i ON i.task_id = t.id
  WHERE t.closed_status IS NULL
),
open_task_plans AS (
  SELECT ob.id AS task_id, cp.plan_rev, cp.request_id, cp.verdict
  FROM open_tasks_base ob
  LEFT JOIN LATERAL (
    SELECT r.plan_rev, r.id AS request_id, d.verdict
    FROM review_request r
    LEFT JOIN decision d ON d.request_id = r.id
    WHERE r.task_id = ob.id AND r.part IS NULL
    ORDER BY r.plan_rev DESC
    LIMIT 1
  ) cp ON true
),
open_approved_progress AS (
  SELECT op.task_id,
         CASE
           WHEN count(x.part) = 0 OR bool_or(x.state <> 'accepted') THEN 'results_due'
           WHEN bool_or(cardinality(x.checks_due) > 0) THEN 'checks_due'
           WHEN bool_or(cardinality(x.repos_due) > 0) THEN 'merge_due'
           ELSE 'evidence_complete'
         END AS state
  FROM open_task_plans op
  JOIN open_tasks_base ob ON ob.id = op.task_id
  LEFT JOIN LATERAL (
    SELECT pp.part, pp.state, pp.checks_due, pp.repos_due
    FROM part_progress pp
    WHERE pp.task_id = op.task_id
    OFFSET 0
  ) x ON true
  WHERE ob.kind = 'work' AND op.verdict = 'approve'
  GROUP BY op.task_id
),
open_task_candidates AS (
  SELECT ob.id, ob.title, ob.kind, ob.parent_id, ob.number, ob.repo, ob.branch, ob.updated_rev,
         CASE
           WHEN ob.kind <> 'work' THEN NULL
           WHEN op.request_id IS NULL THEN 'needs_plan'
           WHEN op.verdict IS DISTINCT FROM 'approve' THEN 'plan_' || COALESCE(op.verdict, 'review')
           ELSE COALESCE(oap.state, 'results_due')
         END AS state,
         ob.closed_status, ob.closed_reason, ob.superseded_by_task, ob.closed_at,
         op.plan_rev, op.request_id, op.verdict,
         (ob.kind = 'work' AND op.verdict = 'approve' AND COALESCE(oap.state, '') = 'evidence_complete') AS is_closed
  FROM open_tasks_base ob
  LEFT JOIN open_task_plans op ON op.task_id = ob.id
  LEFT JOIN open_approved_progress oap ON oap.task_id = ob.id
),
closed_candidates AS (
  SELECT id, title, kind, parent_id, number, repo, branch, updated_rev,
         state, closed_status, closed_reason, superseded_by_task, closed_at,
         plan_rev, request_id, verdict
  FROM open_task_candidates
  WHERE is_closed
  UNION ALL
  SELECT t.id, t.title, t.kind, t.parent_id, i.number, i.repo, i.branch, i.updated_rev,
         t.closed_status AS state,
         t.closed_status, t.closed_reason, t.superseded_by_task, t.closed_at,
         NULL::integer AS plan_rev, NULL::bigint AS request_id, NULL::text AS verdict
  FROM task t
  JOIN item i ON i.task_id = t.id
  WHERE t.closed_status IS NOT NULL
),
open_dep_numbers AS (
  SELECT DISTINCT (regexp_match(
    upper(btrim(dep.value)),
    '^[A-Z][A-Z0-9]{1,9}-([1-9][0-9]{0,17})(?::R[1-9][0-9]?)?$'
  ))[1]::bigint AS number
  FROM open_task_candidates tc
  JOIN plan_part pp ON pp.task_id = tc.id AND pp.plan_rev = tc.plan_rev
  JOIN submission plan_sub ON plan_sub.request_id = tc.request_id
  CROSS JOIN LATERAL jsonb_array_elements_text(
    CASE
      WHEN pp.part ~ '^R[1-9][0-9]*$'
       AND jsonb_typeof(plan_sub.body::jsonb) = 'array'
       AND jsonb_typeof((plan_sub.body::jsonb -> (substring(pp.part, 2)::int - 1)) -> 'Depends') = 'array'
      THEN (plan_sub.body::jsonb -> (substring(pp.part, 2)::int - 1)) -> 'Depends'
      ELSE '[]'::jsonb
    END
  ) AS dep(value)
  WHERE NOT tc.is_closed
    AND tc.request_id IS NOT NULL
    AND upper(btrim(dep.value)) ~ '^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,17}(?::R[1-9][0-9]?)?$'
),
selected_closed_base AS (
  SELECT id, title, kind, parent_id, number, repo, branch, updated_rev,
         state, closed_status, closed_reason, superseded_by_task, closed_at,
         plan_rev, request_id, verdict
  FROM (
    SELECT cc.*,
           row_number() OVER (ORDER BY COALESCE(cc.updated_rev, 0) DESC, cc.number DESC) AS closed_rank
    FROM closed_candidates cc
  ) ranked
  WHERE $1::integer < 0
     OR closed_rank <= $1::integer
     OR number::bigint IN (SELECT number FROM open_dep_numbers)
),
selected_closed_tasks AS (
  SELECT sc.id, sc.title, sc.kind, sc.parent_id, sc.number, sc.repo, sc.branch, sc.updated_rev,
         sc.state, sc.closed_status, sc.closed_reason, sc.superseded_by_task, sc.closed_at,
         COALESCE(sc.plan_rev, cp.plan_rev) AS plan_rev,
         COALESCE(sc.request_id, cp.request_id) AS request_id,
         COALESCE(sc.verdict, cp.verdict) AS verdict,
         true AS is_closed
  FROM selected_closed_base sc
  LEFT JOIN LATERAL (
    SELECT r.plan_rev, r.id AS request_id, d.verdict
    FROM review_request r
    LEFT JOIN decision d ON d.request_id = r.id
    WHERE sc.closed_status IS NOT NULL AND r.task_id = sc.id AND r.part IS NULL
    ORDER BY r.plan_rev DESC
    LIMIT 1
  ) cp ON true
),
selected_tasks AS MATERIALIZED (
  SELECT id, title, kind, parent_id, number, repo, branch, updated_rev,
         state, closed_status, closed_reason, superseded_by_task, closed_at,
         plan_rev, request_id, verdict, false AS is_closed
  FROM open_task_candidates
  WHERE NOT is_closed
  UNION ALL
  SELECT id, title, kind, parent_id, number, repo, branch, updated_rev,
         state, closed_status, closed_reason, superseded_by_task, closed_at,
         plan_rev, request_id, verdict, is_closed
  FROM selected_closed_tasks
),
selected_letters AS MATERIALIZED (
  SELECT l.id, l.sender, l.title, l.body, l.private, l.status, l.created_at,
         m.account, m.thread_key, m.external_id, mt.task_id
  FROM letter l
  JOIN message m ON m.id = l.id
  LEFT JOIN message_task mt ON mt.message_id = l.id
  WHERE $1::integer < 0
     OR l.status = 'pending'
     OR mt.task_id IS NULL
     OR mt.task_id IN (SELECT id FROM selected_tasks)
),
legacy_sync AS (
  SELECT sl.thread_key, sl.task_id,
         first_value(sl.thread_key) OVER (PARTITION BY sl.task_id, sl.title, sl.body ORDER BY sl.id) AS canonical
  FROM selected_letters sl
  WHERE sl.task_id IS NOT NULL
    AND sl.account='local' AND sl.status='linked' AND NOT sl.private AND sl.sender='Вы'
    AND NOT EXISTS (SELECT FROM reply r WHERE r.letter_id=sl.id)
    AND ((sl.title LIKE 'Актуализировать ветку % для слияния в %'
          AND sl.body LIKE 'Требуется актуализировать ветку для слияния в %'
          AND sl.body LIKE '%- Задача: %' AND sl.body LIKE '%- Ветка: %')
      OR (sl.title LIKE 'Синхронизация ветки % с %'
          AND sl.body LIKE 'Требуется синхронизировать ветку % с целевой веткой %'
          AND sl.body LIKE '%vrn-agent merge-sync --continue%'))
    AND NOT EXISTS (SELECT FROM message peer JOIN letter pl ON pl.id=peer.id
                    WHERE peer.thread_key=sl.thread_key AND pl.private)
),
-- Safely cast valid UUID strings to use item(task_id) index, once per referenced target.
superseded_numbers AS MATERIALIZED (
  SELECT si.number AS superseded_by_number,
         st.superseded_by_task
  FROM (SELECT DISTINCT superseded_by_task FROM selected_tasks WHERE superseded_by_task IS NOT NULL) st
  LEFT JOIN item si ON si.task_id = CASE WHEN pg_input_is_valid(st.superseded_by_task, 'uuid') THEN st.superseded_by_task::uuid END
),
active_runs AS (
  SELECT u.* FROM work_run u JOIN selected_tasks st ON st.id=u.task_id
  WHERE u.ended_at IS NULL
),
run_test_guards AS (
  SELECT DISTINCT ON (tg.run_id) tg.run_id, jsonb_build_object(
    'passed',tg.passed,'code_sha',tg.code_sha,'findings_digest',tg.findings_digest,
    'findings',tg.findings,'waived_by_letter',tg.waived_by_letter,'observed_at',tg.observed_at) AS outcome
  FROM test_guard_outcome tg JOIN active_runs u ON u.id=tg.run_id
  ORDER BY tg.run_id,tg.id DESC
),
run_checks AS (
  SELECT o.run_id, jsonb_agg(jsonb_build_object(
    'id',o.id,'check_key',o.check_key,'source',o.source,'code_sha',o.code_sha,
    'passed',o.passed,'exit_code',o.exit_code,'duration_ms',o.duration_ms,
    'evidence_ref',o.evidence_ref,'observed_at',o.observed_at)
    ORDER BY o.check_key) AS outcomes
  FROM (
    SELECT DISTINCT ON (o.run_id,o.check_key) o.*
    FROM run_check_outcome o JOIN active_runs u ON u.id=o.run_id
    ORDER BY o.run_id,o.check_key,o.id DESC
  ) o
  GROUP BY o.run_id
),
task_runs AS (
  SELECT u.task_id, jsonb_agg(jsonb_build_object(
    'id',u.id,'part',u.part,'plan',u.plan_rev,'root',u.root,'branch',u.branch,'base',u.base_sha,'holder',u.holder,
    'session_mode',u.session_mode,'wave_id',u.wave_id,'parent_run_id',u.parent_run_id,
    'tainted',u.tainted,'taint_source',u.taint_source,'tainted_at',u.tainted_at,
    'taint_endorsed_at',u.taint_endorsed_at,'taint_endorsed_by',u.taint_endorsed_by,
    'hold_active',u.hold_active,'hold_actor_id',NULLIF(u.hold_actor_id,''),'hold_reason',NULLIF(u.hold_reason,''),
    'hold_entered_at',u.hold_entered_at,'hold_checkpoint_tree_sha',NULLIF(u.hold_checkpoint_tree_sha,''),
    'hold_last_released_at',u.hold_last_released_at,'hold_last_released_by',NULLIF(u.hold_last_released_by,''),
    'hold_last_released_tree_sha',NULLIF(u.hold_last_released_tree_sha,''),
    'hold_last_changed_files',CASE WHEN jsonb_array_length(u.hold_last_changed_files) > 0 THEN u.hold_last_changed_files END,
    'hold_last_origin',NULLIF(u.hold_last_origin,''),'hold_last_actor_kind',NULLIF(u.hold_last_actor_kind,''),
    'hold_last_a0_invalidated',u.hold_last_a0_invalidated,
    'test_guard',tg.outcome,'check_outcomes',ck.outcomes) ORDER BY u.id) AS runs
  FROM active_runs u
  LEFT JOIN run_test_guards tg ON tg.run_id=u.id
  LEFT JOIN run_checks ck ON ck.run_id=u.id
  GROUP BY u.task_id
),
task_handoffs AS (
  SELECT h.task_id, jsonb_agg(jsonb_build_object(
    'id',h.id,'run',h.run_id,'part',h.part,'plan',h.plan_rev,'from',h.from_holder,'to',h.to_holder,
    'status',h.status,'summary',h.summary,'created_at',h.created_at) ORDER BY h.id) AS handoffs
  FROM run_handoff h JOIN work_run u ON u.id=h.run_id
  JOIN selected_tasks st ON st.id=h.task_id
  WHERE h.status='pending' AND u.ended_at IS NULL
  GROUP BY h.task_id
),
selected_requests AS (
  SELECT r.*,st.is_closed FROM review_request r JOIN selected_tasks st ON st.id=r.task_id
),
request_files AS (
  SELECT f.request_id, jsonb_agg(jsonb_build_object('name',f.name,'digest',f.digest) ORDER BY f.name) AS files
  FROM desk_pdf f JOIN selected_requests r ON r.id=f.request_id
  GROUP BY f.request_id
),
request_comments AS (
  SELECT dc.request_id, jsonb_agg(jsonb_build_object(
    'id',dc.id,'file_path',dc.file_path,'line_number',dc.line_number,
    'line_key',dc.line_key,'commit_sha',dc.commit_sha,'body',dc.body,
    'author',dc.author,'actor_id',dca.id,
    'actor_name',COALESCE(NULLIF(dca.display_name,''),dc.author),
    'created_at',dc.created_at) ORDER BY dc.id) AS comments
  FROM review_diff_comment dc JOIN selected_requests r ON r.id=dc.request_id
  LEFT JOIN actor dca ON dca.id=dc.author
  GROUP BY dc.request_id
),
request_evidence AS (
  SELECT e.request_id, jsonb_agg(jsonb_build_object(
    'capability',e.capability,'requirement',e.requirement,'scenario',e.scenario,
    'required',e.required,'requirement_version',e.requirement_version,'c4_test',e.c4_test,
    'test',e.executed_test,'status',e.status,'sha',e.code_sha,'tree_sha',e.tree_sha
    ) ORDER BY e.position,e.id) AS evidence
  FROM review_scenario_evidence e JOIN selected_requests r ON r.id=e.request_id
  GROUP BY e.request_id
),
selected_plan_inputs AS (
  SELECT pi.* FROM plan_input pi JOIN selected_tasks st ON (st.id,st.plan_rev)=(pi.task_id,pi.plan_rev)
),
selected_input_versions AS (
  SELECT v.*
  FROM (SELECT DISTINCT input_task_id,input_part FROM selected_plan_inputs) src
  -- Apply the input key inside the view before resolving its accepted version.
  CROSS JOIN LATERAL (
    SELECT aiv.* FROM accepted_input_version aiv
    WHERE aiv.task_id=src.input_task_id AND aiv.part=src.input_part
    OFFSET 0
  ) v
),
part_inputs AS (
  SELECT pi.task_id,pi.plan_rev,pi.part, jsonb_agg(jsonb_build_object(
    'task_id',pi.input_task_id,'task','VRN-'||ii.number,'task_number',ii.number,'title',it.title,'part',pi.input_part,
    'request_id',aiv.request_id,'version',aiv.version,'criterion_rev',aiv.criterion_rev,'artifact_ref',aiv.artifact_ref)
    ORDER BY pi.input_task_id,pi.input_part) AS inputs
  FROM selected_plan_inputs pi
  JOIN task it ON it.id=pi.input_task_id JOIN item ii ON ii.task_id=pi.input_task_id
  LEFT JOIN selected_input_versions aiv ON aiv.task_id=pi.input_task_id AND aiv.part=pi.input_part
  GROUP BY pi.task_id,pi.plan_rev,pi.part
),
input_checks AS (
  SELECT ic.task_id,ic.plan_rev,ic.part,ic.id,ic.is_latest, jsonb_build_object(
    'id',ic.id,'plan',ic.plan_rev,'part',ic.part,'digest',ic.input_set_digest,
    'status',ic.status,'is_latest',ic.is_latest,'opened_at',ic.opened_at,
    'passed',ic.passed,'evidence',ic.evidence_ref,'actor',ic.actor_id,
    'observed_at',ic.observed_at,'inputs',ic.inputs) AS input_check
  FROM selected_tasks st
  -- Keep the view's dependency checks bounded to the selected task.
  CROSS JOIN LATERAL (
    SELECT ic.* FROM input_check_view ic WHERE ic.task_id=st.id OFFSET 0
  ) ic
),
task_input_checks AS (
  SELECT task_id, jsonb_agg(input_check ORDER BY id DESC) AS input_checks
  FROM input_checks
  GROUP BY task_id
),
latest_input_checks AS (
  SELECT DISTINCT ON (task_id,plan_rev,part) task_id,plan_rev,part,input_check
  FROM input_checks
  WHERE is_latest
  ORDER BY task_id,plan_rev,part,id DESC
),
part_test_guards AS (
  SELECT DISTINCT ON (tg.task_id,tg.plan_rev,tg.part) tg.task_id,tg.plan_rev,tg.part, jsonb_build_object(
    'id',tg.id,'run',tg.run_id,'request',tg.request_id,
    'passed',tg.passed,'code_sha',tg.code_sha,'findings_digest',tg.findings_digest,
    'findings',tg.findings,'waived_by_letter',tg.waived_by_letter,'evidence',tg.evidence_ref,
    'observed_at',tg.observed_at) AS outcome
  FROM test_guard_outcome tg JOIN selected_tasks st ON (st.id,st.plan_rev)=(tg.task_id,tg.plan_rev)
  ORDER BY tg.task_id,tg.plan_rev,tg.part,tg.id DESC
),
part_checks AS (
  SELECT o.task_id,o.plan_rev,o.part, jsonb_agg(jsonb_build_object(
    'id',o.id,'run',o.run_id,'check_key',o.check_key,'source',o.source,'code_sha',o.code_sha,
    'passed',o.passed,'exit_code',o.exit_code,'duration_ms',o.duration_ms,
    'evidence_ref',o.evidence_ref,'observed_at',o.observed_at)
    ORDER BY o.check_key) AS outcomes
  FROM (
    SELECT DISTINCT ON (o.task_id,o.plan_rev,o.part,o.check_key) o.*
    FROM run_check_outcome o JOIN selected_tasks st ON (st.id,st.plan_rev)=(o.task_id,o.plan_rev)
    ORDER BY o.task_id,o.plan_rev,o.part,o.check_key,o.id DESC
  ) o
  GROUP BY o.task_id,o.plan_rev,o.part
),
selected_part_progress AS (
  SELECT pp.*
  FROM selected_tasks st
  CROSS JOIN LATERAL (
    SELECT a.* FROM part_progress a WHERE a.task_id=st.id OFFSET 0
  ) pp
),
selected_critical_gates AS (
  SELECT cg.*
  FROM selected_tasks st
  CROSS JOIN LATERAL (
    SELECT g.* FROM critical_gate g WHERE g.task_id=st.id OFFSET 0
  ) cg
),
task_parts AS (
  SELECT pc.task_id, jsonb_agg(jsonb_build_object(
    'key',pc.part,'text',c.meaning,'source',c.source_version_id,
    'paths',scope.paths,'previousPaths',prior_scope.paths,
    'depends',(plan_sub.body::jsonb -> (substring(pc.part,2)::int-1)) -> 'Depends',
    'required_checks',CASE WHEN cardinality(pp.required_checks) > 0 THEN to_jsonb(pp.required_checks) END,
    'version',c.revision,'previous',pr.meaning,'previousSource',pr.source_version_id,
    'critical',case when g.letter_id is not null and a.state <> 'accepted' and st.verdict='approve'
        then jsonb_build_object('letter',g.letter_id,'status',g.status) end,
    'state',a.state,'request',a.request_id,'body',sub.body,'commits',a.commits,
    'reason',d.reason,'due',a.repos_due,'checks_due',CASE WHEN cardinality(a.checks_due) > 0 THEN to_jsonb(a.checks_due) END,
    'diff_comments',dc.comments,'inputs',pi.inputs,'input_check',ic.input_check,
    'test_guard',tg.outcome,'check_outcomes',ck.outcomes)
    || CASE WHEN prg.request_id IS NOT NULL THEN jsonb_build_object('pair_range', jsonb_build_object(
         'base_sha',prg.base_sha,'tip_sha',prg.tip_sha,'tree_sha',prg.tree_sha,'commits',prg.commits))
       ELSE '{}'::jsonb END
    || CASE WHEN fs.request_id IS NOT NULL THEN jsonb_build_object('fact_sheet',fs.sheet) ELSE '{}'::jsonb END
    || CASE WHEN gs.request_id IS NOT NULL THEN jsonb_build_object('git_snapshot', jsonb_build_object(
         'repo',gs.repo,'base_sha',gs.base_sha,'base_tree_sha',gs.base_tree_sha,
         'head_sha',gs.head_sha,'tree_sha',gs.tree_sha,'file_blobs',gs.file_blobs))
       ELSE '{}'::jsonb END
    ORDER BY substring(pc.part,2)::int) AS parts
  FROM part_criterion pc JOIN criterion c USING(task_id,code,revision)
  JOIN plan_part pp ON (pp.task_id,pp.plan_rev,pp.part)=(pc.task_id,pc.plan_rev,pc.part)
  JOIN selected_tasks st ON (pc.task_id,pc.plan_rev)=(st.id,st.plan_rev)
  LEFT JOIN submission plan_sub ON plan_sub.request_id=st.request_id
  LEFT JOIN desk_scope scope ON (scope.task_id,scope.plan_rev,scope.part)=(pc.task_id,pc.plan_rev,pc.part)
  LEFT JOIN desk_scope prior_scope ON (prior_scope.task_id,prior_scope.plan_rev,prior_scope.part)=(pc.task_id,pc.plan_rev-1,pc.part)
  LEFT JOIN part_criterion prior ON prior.task_id=pc.task_id AND prior.plan_rev=pc.plan_rev-1
        AND prior.part=pc.part AND prior.code=pc.code
  LEFT JOIN criterion pr ON pr.task_id=prior.task_id AND pr.code=prior.code AND pr.revision=prior.revision
  LEFT JOIN selected_part_progress a ON a.task_id=pc.task_id AND a.part=pc.part
  LEFT JOIN selected_critical_gates g ON g.task_id=pc.task_id AND g.part=pc.part
  LEFT JOIN submission sub ON sub.request_id=a.request_id
  LEFT JOIN decision d ON d.request_id=a.request_id
  LEFT JOIN request_comments dc ON dc.request_id=a.request_id
  LEFT JOIN part_inputs pi ON (pi.task_id,pi.plan_rev,pi.part)=(pc.task_id,pc.plan_rev,pc.part)
  LEFT JOIN latest_input_checks ic ON (ic.task_id,ic.plan_rev,ic.part)=(pc.task_id,pc.plan_rev,pc.part)
  LEFT JOIN part_test_guards tg ON (tg.task_id,tg.plan_rev,tg.part)=(pc.task_id,pc.plan_rev,pc.part)
  LEFT JOIN part_checks ck ON (ck.task_id,ck.plan_rev,ck.part)=(pc.task_id,pc.plan_rev,pc.part)
  LEFT JOIN pair_result_range prg ON prg.request_id=a.request_id
  LEFT JOIN desk_commit_fact_sheet fs ON fs.request_id=a.request_id
  LEFT JOIN review_request_git_snapshot gs ON gs.request_id=a.request_id
  GROUP BY pc.task_id
),
task_history AS (
  SELECT r.task_id, jsonb_agg(jsonb_build_object(
    'id',r.id,'plan',r.plan_rev,'key',r.part,
    'files',f.files,
    'publication',CASE WHEN j.request_id IS NOT NULL THEN jsonb_build_object(
      'issue',j.issue,'body',j.body,'server',j.server,'status',j.status,'comment',j.comment_id) END,
    'result_risk',risk.profile,'ref',r.artifact_ref,'body',s.body,'commits',r.commits,'at',r.requested_at,
    'decision',dd.verdict,'reason',dd.reason,'when',dd.decided_at,
    'actor_id',dd.actor_id,'actor_name',COALESCE(NULLIF(da.display_name,''),dd.actor_id),
    'checkout',CASE WHEN u.id IS NOT NULL THEN jsonb_build_object(
      'branch',u.branch,'base',u.base_sha,'run',u.id,'holder',u.holder) END,
    'proof',(SELECT observed_head FROM git_proof WHERE request_id=r.id LIMIT 1))
    || CASE WHEN o.request_id IS NOT NULL THEN
         jsonb_build_object('openspec', jsonb_build_object(
           'change', coalesce(o.bundle ->> 'change', ''),
           'files', COALESCE((
             SELECT jsonb_agg(
               jsonb_build_object('path', coalesce(f ->> 'path', ''))
               || CASE
                 WHEN f ->> 'body' IS NOT NULL
                   THEN jsonb_build_object('body_sha256', encode(sha256(convert_to(f ->> 'body', 'UTF8')), 'hex'))
                 WHEN coalesce(f ->> 'body_sha256', '') <> ''
                   THEN jsonb_build_object('body_sha256', f ->> 'body_sha256')
                 ELSE '{}'::jsonb
               END
               ORDER BY ord
             )
             FROM jsonb_array_elements(
               CASE WHEN jsonb_typeof(o.bundle -> 'files') = 'array' THEN o.bundle -> 'files' ELSE '[]'::jsonb END
             ) WITH ORDINALITY AS t(f, ord)
           ), '[]'::jsonb)
         ))
       ELSE '{}'::jsonb END
    || CASE WHEN ev.request_id IS NOT NULL THEN jsonb_build_object('evidence',ev.evidence) ELSE '{}'::jsonb END
    || CASE WHEN dc.request_id IS NOT NULL THEN jsonb_build_object('diff_comments',dc.comments) ELSE '{}'::jsonb END
    || CASE WHEN prg.request_id IS NOT NULL THEN jsonb_build_object('pair_range', jsonb_build_object(
         'base_sha',prg.base_sha,'tip_sha',prg.tip_sha,'tree_sha',prg.tree_sha,'commits',prg.commits))
       ELSE '{}'::jsonb END
    || CASE WHEN fs.request_id IS NOT NULL THEN jsonb_build_object('fact_sheet',fs.sheet) ELSE '{}'::jsonb END
    || CASE WHEN gs.request_id IS NOT NULL THEN jsonb_build_object('git_snapshot', jsonb_build_object(
         'repo',gs.repo,'base_sha',gs.base_sha,'base_tree_sha',gs.base_tree_sha,
         'head_sha',gs.head_sha,'tree_sha',gs.tree_sha,'file_blobs',gs.file_blobs))
       ELSE '{}'::jsonb END
    ORDER BY r.id DESC) AS history
  FROM selected_requests r
  LEFT JOIN decision dd ON r.id=dd.request_id
  LEFT JOIN actor da ON da.id=dd.actor_id
  LEFT JOIN submission s ON s.request_id=r.id
  LEFT JOIN request_files f ON f.request_id=r.id
  LEFT JOIN jira_comment j ON j.request_id=r.id
  LEFT JOIN desk_result_risk risk ON risk.request_id=r.id
  LEFT JOIN work_run u ON u.request_id=r.id
  LEFT JOIN desk_openspec o ON o.request_id=r.id AND NOT r.is_closed
  LEFT JOIN request_evidence ev ON ev.request_id=r.id
  LEFT JOIN request_comments dc ON dc.request_id=r.id
  LEFT JOIN pair_result_range prg ON prg.request_id=r.id
  LEFT JOIN desk_commit_fact_sheet fs ON fs.request_id=r.id
  LEFT JOIN review_request_git_snapshot gs ON gs.request_id=r.id
  GROUP BY r.task_id
)
SELECT jsonb_build_object(
 'rev',(SELECT rev FROM desk_meta),
 'tasks',COALESCE((SELECT jsonb_agg(to_jsonb(x) ORDER BY x.number) FROM (
   SELECT st.id,st.title,st.kind,st.parent_id AS parent,st.number,st.repo,st.branch,st.updated_rev,
          r.runs,h.handoffs,st.state,st.closed_status,st.closed_reason,
          COALESCE('VRN-'||sn.superseded_by_number, st.superseded_by_task) AS superseded_by,
          sn.superseded_by_number,st.closed_at,
          st.plan_rev AS plan,st.request_id AS request,st.verdict,
          p.parts,ic.input_checks,rh.history
   FROM selected_tasks st
   LEFT JOIN superseded_numbers sn ON sn.superseded_by_task=st.superseded_by_task
   LEFT JOIN task_runs r ON r.task_id=st.id
   LEFT JOIN task_handoffs h ON h.task_id=st.id
   LEFT JOIN task_parts p ON p.task_id=st.id
   LEFT JOIN task_input_checks ic ON ic.task_id=st.id
   LEFT JOIN task_history rh ON rh.task_id=st.id
 ) x),'[]'::jsonb),
 'letters',COALESCE((SELECT jsonb_agg(to_jsonb(x) ORDER BY x.id DESC) FROM (
   SELECT sl.id,sl.sender,sl.title,sl.body,sl.private,sl.status,sl.created_at,
          sl.account='maildir' AS imported,sl.task_id AS task,coalesce(ls.canonical,sl.thread_key) AS thread,sl.external_id AS external,r.parent_id AS parent,
          q.options,q.answer,q.answered_at,q.recommended_option,q.recommend_reason,q.answered_by,
          (SELECT jsonb_agg(jsonb_build_object(
            'task',qi.task_id,'option',qi.option_value,'reason',qi.reason)
            ORDER BY qi.task_id,qi.option_value)
           FROM question_impact qi WHERE qi.letter_id=sl.id) AS impacts,
          case when h.letter_id is not null then jsonb_build_object(
            'part',h.part,'plan',h.plan_rev,'before',h.baseline,'change',h.change_text,
            'allowed',h.allowed,'verdict',h.verdict,'reason',h.reason,'page_sha256',h.page_sha256,
            'actor',h.actor_id,'decided_at',h.decided_at) end AS critical,
          case when lc.letter_id is not null then jsonb_build_object(
            'part',lc.part,'plan',lc.plan_rev,'plan_request',lc.plan_request_id,
            'version',lc.criterion_rev,'current_version',cur_pc.revision,'current_plan',COALESCE(lst.plan_rev, fallback_plan.plan_rev),
            'status',case when cur_pc.revision = lc.criterion_rev then 'current' else 'changed' end) end AS criterion,
          case when mp.message_id is not null then jsonb_build_object(
            'channel',mp.channel,'sender_kind',mp.sender_kind,
            'ingress_principal_id',mp.ingress_principal_id,'author_principal_id',mp.author_principal_id,
            'integrity',mp.integrity,'confidentiality',mp.confidentiality,
            'sanitized_blob_sha256',mp.sanitized_blob_sha256,'original_sha256',mp.original_sha256,
            'audit_findings',mp.audit_findings,'suggested_task_id',mp.suggested_task_id,
            'received_at',mp.received_at) end AS provenance,
          coalesce(h.obsolete, q.letter_id IS NOT NULL AND q.answer IS NULL AND q.plan_rev IS DISTINCT FROM coalesce(COALESCE(lst.plan_rev, fallback_plan.plan_rev),0)) AS obsolete
   FROM selected_letters sl
   LEFT JOIN message_provenance mp ON mp.message_id=sl.id
   LEFT JOIN legacy_sync ls ON ls.thread_key=sl.thread_key AND ls.task_id=sl.task_id
   LEFT JOIN reply r ON r.letter_id=sl.id
   LEFT JOIN question q ON q.letter_id=sl.id
   LEFT JOIN LATERAL (
     SELECT ch.* FROM critical_history ch WHERE ch.letter_id=sl.id OFFSET 0
   ) h ON true
   LEFT JOIN selected_tasks lst ON lst.id=sl.task_id
   LEFT JOIN LATERAL (
     SELECT rr.plan_rev
     FROM review_request rr
     WHERE sl.task_id IS NOT NULL AND lst.id IS NULL AND rr.task_id=sl.task_id AND rr.part IS NULL
     ORDER BY rr.plan_rev DESC
     LIMIT 1
   ) fallback_plan ON true
   LEFT JOIN letter_criterion lc ON lc.letter_id=sl.id
   LEFT JOIN part_criterion cur_pc ON cur_pc.task_id=lc.task_id AND cur_pc.plan_rev=COALESCE(lst.plan_rev, fallback_plan.plan_rev) AND cur_pc.part=lc.part AND cur_pc.code=lc.code
 ) x),'[]'::jsonb),
 'sources',CASE WHEN $2::boolean THEN COALESCE((SELECT jsonb_agg(to_jsonb(x) ORDER BY x.id DESC) FROM (
    SELECT n.*,v.object_key,v.revision,v.source_id,v.digest,
       (SELECT jsonb_agg(to_jsonb(e) ORDER BY e.locator) FROM architecture_link e WHERE e.source_version_id=n.id) AS links
    FROM note n JOIN source_version v USING(id)
 ) x),'[]'::jsonb) ELSE '[]'::jsonb END,
 'oob_commits',COALESCE((SELECT jsonb_agg(to_jsonb(x) ORDER BY x.detected_at DESC, x.id DESC) FROM (
    SELECT o.id,o.repo,o.branch,o.commit_sha,o.parent_sha,o.author,o.committed_at,
           o.subject,o.files,o.affected_c4,o.affected_specs,o.affected_adrs,
           o.active_task_overlaps,o.reflexion_ok,o.letter_id,o.status,
           o.linked_task_id,o.detected_at
    FROM git_oob_commit o
    ORDER BY o.detected_at DESC, o.id DESC
    LIMIT 50
 ) x),'[]'::jsonb)
)::jsonb AS state;
