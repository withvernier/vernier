-- Queries for Observability, Reports, PGops, and URI domains (R6).

-- name: ListDayReviewPriorityDetails :many
SELECT (CASE WHEN p_ids.part = '' THEN plan.request_id ELSE part.request_id END)::bigint AS request_id,
       i.number,
       p_ids.part::text AS part,
       t.title
FROM unnest(sqlc.arg(task_ids)::text[]) WITH ORDINALITY AS t_ids(task_id, ord)
JOIN unnest(sqlc.arg(parts)::text[]) WITH ORDINALITY AS p_ids(part, ord) USING (ord)
JOIN item i ON i.task_id = t_ids.task_id::uuid
JOIN task t ON t.id = i.task_id
JOIN current_plan plan ON plan.task_id = i.task_id
LEFT JOIN current_part part ON part.task_id = plan.task_id AND part.plan_rev = plan.plan_rev AND part.part = p_ids.part
ORDER BY 1;

-- name: ListTokenWasteTelemetry :many
SELECT tokens_in,
       tokens_out,
       cached_tokens,
       cache_creation_tokens,
       skill_sha,
       status,
       CASE WHEN jsonb_typeof(ledger) = 'object' AND ledger <> '{}'::jsonb THEN ledger END::jsonb AS ledger
FROM run_telemetry
WHERE created_at >= sqlc.arg(since)::timestamptz
  AND created_at <= sqlc.arg(until)::timestamptz;

-- name: LoadWaveEconomicsFacts :one
WITH downstream_runs AS (
	SELECT c.run_id FROM run_check_outcome c WHERE c.observed_at >= sqlc.arg(since)::timestamptz AND c.observed_at <= sqlc.arg(cutoff)::timestamptz
	UNION
	SELECT w.id FROM work_run w JOIN review_request r ON r.id = w.request_id
	LEFT JOIN decision d ON d.request_id = r.id AND d.decided_at <= sqlc.arg(cutoff)::timestamptz
	WHERE r.requested_at <= sqlc.arg(cutoff)::timestamptz AND (d.decided_at IS NULL OR d.decided_at >= sqlc.arg(since)::timestamptz OR EXISTS (
	    SELECT FROM autonomy_audit_log l WHERE l.request_id = r.id AND l.stage = 'A4'
	      AND l.created_at <= sqlc.arg(cutoff)::timestamptz AND l.updated_at >= sqlc.arg(since)::timestamptz
	))
), dispatches AS (
	SELECT d.*, CASE
	    WHEN t.run_id > 0 AND d.work_run_id > 0 AND t.run_id <> d.work_run_id THEN 0
	    ELSE coalesce(nullif(d.work_run_id, 0), t.run_id, 0) END AS linked_run
	FROM coordinator_dispatch d
	LEFT JOIN run_telemetry t ON t.dispatch_id = d.id AND t.actor_kind = 'worker' AND t.created_at <= sqlc.arg(cutoff)::timestamptz
	WHERE d.created_at < sqlc.arg(cutoff)::timestamptz AND (d.ended_at IS NULL OR d.ended_at >= sqlc.arg(since)::timestamptz
	      OR coalesce(nullif(d.work_run_id, 0), t.run_id) IN (SELECT run_id FROM downstream_runs))
), attempts AS (
	SELECT 'dispatch:' || d.id AS id, coalesce(nullif(d.repo, ''), i.repo, '') AS project, d.linked_run AS run_id,
	       d.task_id, d.part_key AS part, d.plan_version AS plan, d.created_at AS created,
	       d.started_at AS start, d.ended_at AS "end", d.status,
	       d.trigger_event IN ('retry', 'resume', 'auto_resume') AS queued_on_create,
	       coalesce(prev.ended_at <= d.created_at AND (
	           prev.status = 'failed' OR EXISTS (
	               SELECT FROM run_check_outcome c WHERE c.run_id = prev.work_run_id
	                 AND NOT c.passed AND c.tree_sha <> '' AND c.observed_at <= d.created_at
	           )), false) AS corrective
	FROM dispatches d LEFT JOIN item i ON i.task_id = d.task_id
	LEFT JOIN LATERAL (
		SELECT p.work_run_id, p.status, p.ended_at, count(*) OVER () AS candidates
		FROM coordinator_dispatch p
		WHERE p.task_id = d.task_id AND p.part_key = d.part_key AND p.plan_version = d.plan_version
		  AND p.ended_at <= d.created_at AND (p.resumed_by_dispatch_id = d.id
		       OR (d.trigger_event = 'retry' AND d.trigger_rev > 0 AND p.trigger_rev = d.trigger_rev))
		LIMIT 1
	) prev ON prev.candidates = 1
	UNION ALL
	SELECT 'run:' || w.id, coalesce(i.repo, ''), w.id, w.task_id, w.part, w.plan_rev,
	       w.started_at, w.started_at, w.ended_at, '', false, false
	FROM work_run w LEFT JOIN item i ON i.task_id = w.task_id
	WHERE w.started_at < sqlc.arg(cutoff)::timestamptz AND (w.ended_at IS NULL OR w.ended_at >= sqlc.arg(since)::timestamptz
	      OR w.id IN (SELECT run_id FROM downstream_runs))
	  AND (w.wave_id IS NOT NULL OR EXISTS (
	      SELECT FROM run_telemetry t WHERE t.run_id = w.id AND t.actor_kind = 'worker' AND t.created_at <= sqlc.arg(cutoff)::timestamptz
	  ))
	  AND NOT EXISTS (SELECT FROM coordinator_dispatch d WHERE d.work_run_id = w.id AND d.created_at < sqlc.arg(cutoff)::timestamptz)
	  AND NOT EXISTS (SELECT FROM dispatches d WHERE d.linked_run = w.id)
), attributed AS (
	SELECT a.*, w.wave_id, w.request_id, w.outcome AS run_outcome, w.ended_at AS run_end
	FROM attempts a LEFT JOIN work_run w ON w.id = a.run_id AND w.task_id = a.task_id
		AND w.part = a.part AND w.plan_rev = a.plan AND w.started_at < sqlc.arg(cutoff)::timestamptz
), scopes AS (
	SELECT run_id, min(project) AS project, min(wave_id::text) AS wave_id, max(request_id) AS request_id
	FROM attributed WHERE run_id > 0
	GROUP BY run_id HAVING count(DISTINCT project) = 1
), part_basis_mat AS MATERIALIZED (
	SELECT pb.task_id, pb.plan_rev, pb.part, pb.target_branches, pb.criteria
	FROM part_basis pb
	WHERE pb.task_id IN (SELECT task_id FROM attributed WHERE task_id IS NOT NULL)
), execution AS (
	SELECT a.id, a.project, coalesce(a.wave_id::text, '') AS wave_id, a.created,
	       a.start, a."end", a.queued_on_create,
	       CASE
	           WHEN r.id IS NOT NULL AND (latest.id <> r.id OR stale.changed OR verdict.verdict = 'return')
	               THEN 'discarded'
	           WHEN r.id IS NOT NULL AND verdict.verdict = 'approve' THEN 'accepted'
	           WHEN r.id IS NOT NULL THEN 'pending'
	           WHEN a."end" <= sqlc.arg(cutoff)::timestamptz AND (a.status IN ('failed', 'stopped')
	               OR (a.run_end <= sqlc.arg(cutoff)::timestamptz AND a.run_outcome IN ('stopped', 'superseded'))) THEN 'discarded'
	           WHEN a."end" IS NULL OR a."end" > sqlc.arg(cutoff)::timestamptz THEN 'pending'
	           ELSE 'unknown'
	       END AS outcome,
	       a.corrective OR coalesce(prior.verdict = 'return', false) AS rework
	FROM attributed a
	LEFT JOIN review_request r ON r.id = a.request_id AND r.requested_at <= sqlc.arg(cutoff)::timestamptz
	LEFT JOIN decision verdict ON verdict.request_id = r.id AND verdict.decided_at <= sqlc.arg(cutoff)::timestamptz
	LEFT JOIN LATERAL (
	    SELECT q.id FROM review_request q WHERE q.task_id = r.task_id AND q.part = r.part
	      AND q.requested_at <= sqlc.arg(cutoff)::timestamptz ORDER BY q.id DESC LIMIT 1
	) latest ON true
	LEFT JOIN LATERAL (
	    SELECT (b.criteria, b.target_branches) IS DISTINCT FROM (old.criteria, old.target_branches) AS changed
	    FROM review_request q JOIN decision d ON d.request_id = q.id
	    JOIN part_basis_mat old ON old.task_id = r.task_id AND old.part = r.part AND old.plan_rev = r.plan_rev
	    LEFT JOIN part_basis_mat b ON b.task_id = q.task_id AND b.part = r.part AND b.plan_rev = q.plan_rev
	    WHERE q.task_id = r.task_id AND q.part IS NULL AND q.plan_rev > r.plan_rev
	      AND q.requested_at <= sqlc.arg(cutoff)::timestamptz AND d.verdict = 'approve' AND d.decided_at <= sqlc.arg(cutoff)::timestamptz
	      AND (b.criteria, b.target_branches) IS DISTINCT FROM (old.criteria, old.target_branches)
	    LIMIT 1
	) stale ON true
	LEFT JOIN LATERAL (
	    SELECT d.verdict FROM review_request q LEFT JOIN decision d ON d.request_id = q.id AND d.decided_at <= a.start
	    WHERE q.task_id = a.task_id AND q.part = a.part AND q.plan_rev = a.plan AND q.requested_at < a.start
	    ORDER BY q.id DESC LIMIT 1
	) prior ON true
), checks AS (
	SELECT c.id, s.project, coalesce(s.wave_id, '') AS wave_id,
	       c.tree_sha AS tree, c.observed_at AS observed, c.duration_ms, c.passed
	FROM run_check_outcome c JOIN scopes s ON s.run_id = c.run_id
	WHERE c.observed_at >= sqlc.arg(since)::timestamptz AND c.observed_at <= sqlc.arg(cutoff)::timestamptz
), gates AS (
	SELECT r.id AS request_id, s.project, coalesce(s.wave_id, '') AS wave_id,
	       r.task_id::text AS task, r.part, coalesce(CASE WHEN jsonb_typeof(r.commits) = 'object' AND r.commits <> '{}'::jsonb THEN r.commits::text END, r.artifact_ref) AS revision, k.kind,
	       coalesce(a.risk_tier, '') AS risk,
	       CASE WHEN jsonb_typeof(a.gate_snapshot) = 'object' AND a.gate_snapshot ? 'control_level' THEN
	           jsonb_build_array(a.autonomy_mode, a.gate_snapshot->>'control_level',
	               a.gate_snapshot->>'auto_stage', a.gate_snapshot->>'max_auto_risk',
	               a.gate_snapshot->>'merge_target_mode', a.gate_snapshot->>'hedwig_policy',
	               a.gate_snapshot->>'audit_sample_pct', a.gate_snapshot->>'lease_expired')::text
	           ELSE '' END AS policy,
	       coalesce(a.action, '') AS action,
	       CASE WHEN k.kind = 'A2' AND d.verdict IS NOT NULL THEN d.verdict
	            WHEN k.kind = 'A2' AND next.requested_at IS NOT NULL THEN 'superseded'
	            WHEN a.status IN ('merged', 'vetoed', 'reverted', 'overridden', 'failed') THEN a.status
	            ELSE 'unresolved' END AS outcome,
	       CASE WHEN k.kind = 'A2' THEN r.requested_at ELSE a.created_at END AS opened,
	       a.created_at AS actionable,
	       CASE WHEN k.kind = 'A2' THEN d.decided_at END AS resolved, next.requested_at AS superseded,
	       t.closed_at
	FROM scopes s JOIN review_request r ON r.id = s.request_id AND r.requested_at <= sqlc.arg(cutoff)::timestamptz
	JOIN task t ON t.id = r.task_id
	CROSS JOIN (SELECT 'A2'::text AS kind UNION ALL SELECT 'A4'::text AS kind) AS k
	LEFT JOIN decision d ON d.request_id = r.id AND d.decided_at <= sqlc.arg(cutoff)::timestamptz
	LEFT JOIN LATERAL (
	    SELECT l.action, l.status, l.risk_tier, l.autonomy_mode, l.gate_snapshot, l.created_at
	    FROM autonomy_audit_log l WHERE l.request_id = r.id AND l.stage = k.kind
	      AND l.created_at <= sqlc.arg(cutoff)::timestamptz AND l.updated_at <= sqlc.arg(cutoff)::timestamptz
	    ORDER BY l.updated_at DESC, l.id DESC LIMIT 1
	) a ON true
	LEFT JOIN LATERAL (
	    SELECT q.requested_at FROM review_request q WHERE q.task_id = r.task_id AND q.part = r.part
	      AND q.id > r.id AND q.requested_at <= sqlc.arg(cutoff)::timestamptz ORDER BY q.id LIMIT 1
	) next ON true
	WHERE (k.kind = 'A2' OR a.action IS NOT NULL)
	  AND (r.requested_at >= sqlc.arg(since)::timestamptz OR coalesce(d.decided_at, next.requested_at, sqlc.arg(cutoff)::timestamptz) >= sqlc.arg(since)::timestamptz
	       OR a.created_at >= sqlc.arg(since)::timestamptz)
)
SELECT coalesce((SELECT jsonb_agg(to_jsonb(e) ORDER BY e.id) FROM execution e
                 WHERE (e."end" IS NULL OR e."end" >= sqlc.arg(since)::timestamptz)
                   AND (e.start IS DISTINCT FROM e."end" OR e.start IS NULL OR e.wave_id <> ''
                        OR e.queued_on_create OR e.outcome IN ('accepted', 'discarded'))), '[]'::jsonb)::jsonb AS attempts,
       coalesce((SELECT jsonb_agg(to_jsonb(c) ORDER BY c.id) FROM checks c), '[]'::jsonb)::jsonb AS checks,
       coalesce((SELECT jsonb_agg(to_jsonb(g) ORDER BY g.opened, g.request_id) FROM gates g), '[]'::jsonb)::jsonb AS gates;

-- name: LoadWaveEconomicsRework :one
WITH project_tasks AS (
    SELECT task_id FROM item WHERE repo = sqlc.arg(project)::text
), dispatches AS (
    SELECT d.id, d.task_id, d.part_key AS part, d.plan_version AS plan_rev, d.created_at,
           d.started_at, d.ended_at, d.status, d.trigger_event, d.resumed_by_dispatch_id,
           d.work_run_id, coalesce(t.run_id, 0) AS telemetry_run_id,
           d.work_run_id > 0 AND t.run_id > 0 AND d.work_run_id <> t.run_id AS conflicting_run
    FROM coordinator_dispatch d
    LEFT JOIN project_tasks p ON p.task_id = d.task_id
    LEFT JOIN run_telemetry t ON t.dispatch_id = d.id AND t.actor_kind = 'worker'
        AND t.created_at <= sqlc.arg(cutoff)::timestamptz AND (t.task_id = '' OR t.task_id = d.task_id::text)
        AND (t.part = '' OR t.part = d.part_key)
    WHERE d.created_at < sqlc.arg(cutoff)::timestamptz AND (d.repo = sqlc.arg(project)::text OR (d.repo = '' AND p.task_id IS NOT NULL))
), dispatch_runs AS (
    SELECT d.*, w.id AS run_id, w.request_id, w.outcome AS run_outcome, w.ended_at AS run_end
    FROM dispatches d
    LEFT JOIN work_run w ON NOT coalesce(d.conflicting_run, false)
        AND w.id = coalesce(nullif(d.work_run_id, 0), nullif(d.telemetry_run_id, 0))
        AND (w.task_id, w.part, w.plan_rev) = (d.task_id, d.part, d.plan_rev)
        AND w.started_at < sqlc.arg(cutoff)::timestamptz
), attempts AS (
    SELECT d.id AS dispatch_id, d.request_id, d.task_id, d.part, d.plan_rev,
           d.created_at, d.started_at, d.ended_at, d.trigger_event,
           (d.work_run_id > 0 OR d.telemetry_run_id > 0) AND d.run_id IS NULL AS bad_link
    FROM dispatch_runs d
    UNION ALL
    SELECT NULL, w.request_id, w.task_id, w.part, w.plan_rev,
           w.started_at, w.started_at, w.ended_at, '', false
    FROM work_run w JOIN project_tasks p USING (task_id)
    WHERE NOT EXISTS (
        SELECT FROM dispatches d WHERE (d.task_id, d.part, d.plan_rev) = (w.task_id, w.part, w.plan_rev)
        AND w.id IN (d.work_run_id, d.telemetry_run_id)
    )
), observed_attempts AS (
    SELECT a.*, coalesce(a.started_at, a.created_at) AS onset
    FROM attempts a
    WHERE coalesce(a.started_at, a.created_at) < sqlc.arg(cutoff)::timestamptz
      AND (a.ended_at IS NULL OR a.ended_at > sqlc.arg(since)::timestamptz OR a.started_at >= sqlc.arg(since)::timestamptz OR a.created_at >= sqlc.arg(since)::timestamptz)
), retry_links AS (
    SELECT a.*, link.predecessor, coalesce(link.candidates, 0) AS retry_candidates
    FROM observed_attempts a
    LEFT JOIN LATERAL (
        SELECT d.id AS predecessor,
               count(*) OVER (PARTITION BY coalesce(d.resumed_by_dispatch_id = a.dispatch_id, false)) AS candidates
        FROM dispatches d
        WHERE (d.task_id, d.part) = (a.task_id, a.part)
          AND d.id <> a.dispatch_id AND d.ended_at BETWEEN d.created_at AND a.created_at
          AND (d.resumed_by_dispatch_id = a.dispatch_id OR (
              a.trigger_event = 'retry' AND d.status IN ('failed', 'stopped', 'skipped')
          ))
        ORDER BY (d.resumed_by_dispatch_id = a.dispatch_id) DESC NULLS LAST, d.id LIMIT 1
    ) link ON true
), part_basis_mat AS MATERIALIZED (
    SELECT pb.task_id, pb.plan_rev, pb.part, pb.criteria
    FROM part_basis pb
    WHERE pb.task_id IN (SELECT task_id FROM retry_links WHERE task_id IS NOT NULL)
), attempt_evidence AS (
    SELECT a.*,
           coalesce(prior.verdict = 'return' AND basis.criteria = old.criteria, false) AS returned,
           coalesce(basis.criteria = predecessor_basis.criteria AND
               ((p.status = 'failed' AND p.started_at IS NOT NULL)
               OR (p.run_outcome = 'superseded' AND p.run_end <= a.onset) OR failed.present), false) AS failed_predecessor,
           coalesce(p.conflicting_run, false) AS conflicting_predecessor
    FROM retry_links a
    LEFT JOIN part_basis_mat basis ON (basis.task_id, basis.part, basis.plan_rev) = (a.task_id, a.part, a.plan_rev)
    LEFT JOIN LATERAL (
        SELECT q.plan_rev, d.verdict
        FROM review_request q
        LEFT JOIN decision d ON d.request_id = q.id AND d.decided_at BETWEEN q.requested_at AND a.onset
        WHERE q.task_id = a.task_id AND q.part = a.part AND q.requested_at < a.onset
          AND q.id IS DISTINCT FROM a.request_id
        ORDER BY q.requested_at DESC, q.id DESC LIMIT 1
    ) prior ON true
    LEFT JOIN part_basis_mat old ON (old.task_id, old.part, old.plan_rev) = (a.task_id, a.part, prior.plan_rev)
    LEFT JOIN dispatch_runs p ON p.id = a.predecessor AND a.retry_candidates = 1
    LEFT JOIN part_basis_mat predecessor_basis ON
        (predecessor_basis.task_id, predecessor_basis.part, predecessor_basis.plan_rev) = (p.task_id, p.part, p.plan_rev)
    LEFT JOIN LATERAL (
        SELECT bool_or(NOT c.passed) AS present
        FROM (
            SELECT DISTINCT ON (o.check_key, o.tree_sha) o.passed
            FROM run_check_outcome o
            WHERE o.run_id = p.run_id AND (o.task_id, o.part, o.plan_rev) = (p.task_id, p.part, p.plan_rev)
              AND o.tree_sha <> '' AND o.observed_at BETWEEN p.started_at AND a.onset
            ORDER BY o.check_key, o.tree_sha, o.observed_at DESC, o.id DESC
        ) c
    ) failed ON true
), rework AS (
    SELECT CASE
             WHEN bad_link OR task_id IS NULL OR conflicting_predecessor THEN 'unknown'
             WHEN returned OR failed_predecessor THEN
                CASE WHEN started_at IS NULL OR started_at < created_at OR ended_at < started_at THEN 'unknown'
                     WHEN ended_at IS NULL THEN 'unresolved'
                     ELSE 'measured' END
             WHEN retry_candidates > 1 OR (retry_candidates = 0 AND trigger_event IN ('retry', 'resume', 'auto_resume'))
                 THEN 'unknown'
             ELSE 'other'
           END AS state,
           greatest(0, extract(epoch FROM least(ended_at, sqlc.arg(cutoff)::timestamptz) - greatest(started_at, sqlc.arg(since)::timestamptz)))::double precision AS seconds
    FROM attempt_evidence
), gate_endpoints AS (
    SELECT r.requested_at, least(d.decided_at, t.closed_at) AS finished_at, successor.requested_at AS superseded_at
    FROM review_request r JOIN project_tasks p USING (task_id)
    JOIN task t ON t.id = r.task_id
    LEFT JOIN decision d ON d.request_id = r.id AND d.decided_at <= sqlc.arg(cutoff)::timestamptz
    LEFT JOIN LATERAL (
        SELECT q.requested_at FROM review_request q
        WHERE q.task_id = r.task_id AND q.part = r.part AND q.id > r.id AND q.requested_at <= sqlc.arg(cutoff)::timestamptz
        ORDER BY q.id LIMIT 1
    ) successor ON true
    WHERE r.part IS NOT NULL AND r.requested_at >= sqlc.arg(since)::timestamptz AND r.requested_at < sqlc.arg(cutoff)::timestamptz
), gates AS (
    SELECT CASE
             WHEN finished_at < requested_at OR superseded_at < requested_at THEN 'unknown'
             WHEN superseded_at IS NOT NULL AND (finished_at IS NULL OR superseded_at < finished_at) THEN 'unknown'
             WHEN finished_at IS NULL OR finished_at > sqlc.arg(cutoff)::timestamptz THEN 'unresolved'
             ELSE 'measured'
           END AS state,
           extract(epoch FROM finished_at - requested_at)::double precision AS seconds
    FROM gate_endpoints
), rework_summary AS (
    SELECT sum(CASE WHEN state = 'measured' THEN seconds END) AS seconds,
           count(*) AS attempts, count(*) FILTER (WHERE state = 'measured') AS measured,
           count(*) FILTER (WHERE state = 'unresolved') AS unresolved,
           count(*) FILTER (WHERE state = 'unknown') AS unknown
    FROM rework
), gate_summary AS (
    SELECT sum(CASE WHEN state = 'measured' THEN seconds END) AS seconds,
           count(*) FILTER (WHERE state = 'measured') AS measured,
           count(*) FILTER (WHERE state = 'unresolved') AS unresolved,
           count(*) FILTER (WHERE state = 'unknown') AS unknown
    FROM gates
)
SELECT r.seconds AS rework_seconds,
       r.attempts AS rework_attempts,
       r.measured AS rework_measured,
       r.unresolved AS rework_unresolved,
       r.unknown AS rework_unknown,
       g.seconds AS gate_seconds,
       g.measured AS gate_measured,
       g.unresolved AS gate_unresolved,
       g.unknown AS gate_unknown
FROM rework_summary r CROSS JOIN gate_summary g;

-- name: ListActivityPendingReviewDetails :many
SELECT i.number,
       p_ids.part::text AS part,
       request.requested_at
FROM unnest(sqlc.arg(task_ids)::text[]) WITH ORDINALITY AS t_ids(task_id, ord)
JOIN unnest(sqlc.arg(parts)::text[]) WITH ORDINALITY AS p_ids(part, ord) USING (ord)
JOIN item i ON i.task_id = t_ids.task_id::uuid
JOIN current_plan plan ON plan.task_id = i.task_id
LEFT JOIN current_part part ON part.task_id = i.task_id AND part.plan_rev = plan.plan_rev AND part.part = p_ids.part
JOIN review_request request ON request.id = CASE WHEN p_ids.part = '' THEN plan.request_id ELSE part.request_id END
ORDER BY request.requested_at DESC, request.id DESC;

-- name: LockRiverBootstrapAdvisory :exec
SELECT pg_catalog.pg_advisory_lock(
    pg_catalog.hashtext('vernier.river.bootstrap'),
    pg_catalog.hashtext(sqlc.arg(river_schema)::text)
);

-- name: ListRagSourceKeys :many
SELECT source_key
FROM rag_sources;

-- name: ListAttentionMetrics :many
SELECT
	COALESCE(NULLIF(dp.repo, ''), NULLIF(i.repo, ''), a.project_id::text)::text AS project,
	COALESCE(awr.wave_id::text, lwr.wave_id::text, '')::text AS wave_id,
	COALESCE(
		cs.control_level || '_' || cs.auto_stage || '_' || cs.max_auto_risk ||
			CASE WHEN cs.chief_enabled THEN '_chief_on' ELSE '_chief_off' END,
		'default'
	)::text AS policy,
	a.status,
	a.attempt_count,
	a.claim_until,
	a.created_at,
	ac.created_at AS action_card_created_at,
	ct.ended_at AS chief_turn_ended_at,
	a.completed_at,
	COALESCE(a.outcome_kind, '')::text AS outcome_kind
FROM task_attention a
LEFT JOIN desk_project dp ON dp.project_id = a.project_id
LEFT JOIN item i ON i.task_id = a.task_id
LEFT JOIN work_run awr ON awr.id = a.assigned_run_id
LEFT JOIN LATERAL (
	SELECT wr.wave_id
	FROM work_run wr
	WHERE wr.task_id = a.task_id
	  AND wr.wave_id IS NOT NULL
	  AND wr.started_at <= sqlc.arg(until)::timestamptz
	  AND (a.part_key IS NULL OR wr.part = a.part_key)
	ORDER BY wr.started_at DESC, wr.id DESC
	LIMIT 1
) lwr ON awr.wave_id IS NULL
LEFT JOIN coordinator_settings cs ON cs.id = 1
LEFT JOIN coordinator_action_card ac ON ac.id = a.action_card_id
LEFT JOIN coordinator_turn ct ON ct.id = a.chief_turn_id
WHERE a.created_at <= sqlc.arg(until)::timestamptz
  AND (
      sqlc.narg(since)::timestamptz IS NULL
      OR a.completed_at IS NULL
      OR a.created_at >= sqlc.narg(since)::timestamptz
      OR a.completed_at >= sqlc.narg(since)::timestamptz
      OR COALESCE(ac.created_at, ct.ended_at, a.completed_at) >= sqlc.narg(since)::timestamptz
  )
ORDER BY a.id;
