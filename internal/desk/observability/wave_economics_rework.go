package observability

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// WaveEconomicsReworkReport contains project-level workflow aggregates.
type WaveEconomicsReworkReport struct {
	Project         string             `json:"project"`
	Cutoff          time.Time          `json:"cutoff"`
	ReworkTime      *float64           `json:"rework_time"`
	DecisionLatency *float64           `json:"decision_latency"`
	ReworkCoverage  WaveTimingCoverage `json:"rework_coverage"`
	GateCoverage    WaveTimingCoverage `json:"decision_latency_coverage"`
}

type WaveTimingCoverage struct {
	State      string `json:"state"`
	Measured   int    `json:"measured"`
	Unresolved int    `json:"unresolved"`
	Unknown    int    `json:"unknown"`
}

// WaveEconomicsRework returns agent-seconds clipped to the window and total
// artifact gate-seconds for part submissions presented in the window. Gate
// seconds end at the first committed decision or task closure. Both values use
// the same database snapshot and expose only project-level sums and counts.
// Runner time uses the available lifecycle bounds and can include unrecorded
// waits within those bounds.
func (reports Reports) WaveEconomicsRework(ctx context.Context, project string, since, cutoff time.Time) (WaveEconomicsReworkReport, error) {
	project = strings.TrimSpace(project)
	if project == "" || since.IsZero() || !since.Before(cutoff) {
		return WaveEconomicsReworkReport{}, fmt.Errorf("wave economics rework requires a project and a nonempty reporting window")
	}
	report := WaveEconomicsReworkReport{Project: project, Cutoff: cutoff}
	var attempts int
	r, g := &report.ReworkCoverage, &report.GateCoverage
	if reports.db != nil {
		err := reports.db.QueryRow(ctx, waveEconomicsReworkSQL, since, cutoff, project).Scan(
			&report.ReworkTime, &attempts, &r.Measured, &r.Unresolved, &r.Unknown,
			&report.DecisionLatency, &g.Measured, &g.Unresolved, &g.Unknown,
		)
		if err != nil {
			return WaveEconomicsReworkReport{}, fmt.Errorf("load wave economics rework: %w", err)
		}
	}
	r.State = waveTimingState(attempts, *r)
	g.State = waveTimingState(g.Measured+g.Unresolved+g.Unknown, *g)
	if r.State == "complete" && report.ReworkTime == nil {
		zero := 0.0
		report.ReworkTime = &zero
	}
	return report, nil
}

func waveTimingState(total int, coverage WaveTimingCoverage) string {
	switch {
	case total == 0:
		return "no_data"
	case coverage.Unresolved > 0 || coverage.Unknown > 0:
		return "partial"
	default:
		return "complete"
	}
}

// Dispatches measure coordinator-managed runner intervals. A worker telemetry
// row can link a legacy dispatch to its run, but multiple telemetry snapshots
// of the same run never create more execution intervals.
const waveEconomicsReworkSQL = `
WITH project_tasks AS (
    SELECT task_id FROM item WHERE repo = $3
), dispatches AS (
    SELECT d.id, d.task_id, d.part_key AS part, d.plan_version AS plan_rev, d.created_at,
           d.started_at, d.ended_at, d.status, d.trigger_event, d.resumed_by_dispatch_id,
           d.work_run_id, coalesce(t.run_id, 0) AS telemetry_run_id,
           d.work_run_id > 0 AND t.run_id > 0 AND d.work_run_id <> t.run_id AS conflicting_run
    FROM coordinator_dispatch d
    LEFT JOIN project_tasks p ON p.task_id = d.task_id
    LEFT JOIN run_telemetry t ON t.dispatch_id = d.id AND t.actor_kind = 'worker'
        AND t.created_at <= $2 AND (t.task_id = '' OR t.task_id = d.task_id::text)
        AND (t.part = '' OR t.part = d.part_key)
    WHERE d.created_at < $2 AND (d.repo = $3 OR (d.repo = '' AND p.task_id IS NOT NULL))
), dispatch_runs AS (
    SELECT d.*, w.id AS run_id, w.request_id, w.outcome AS run_outcome, w.ended_at AS run_end
    FROM dispatches d
    LEFT JOIN work_run w ON NOT coalesce(d.conflicting_run, false)
        AND w.id = coalesce(nullif(d.work_run_id, 0), nullif(d.telemetry_run_id, 0))
        AND (w.task_id, w.part, w.plan_rev) = (d.task_id, d.part, d.plan_rev)
        AND w.started_at < $2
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
    WHERE coalesce(a.started_at, a.created_at) < $2
      AND (a.ended_at IS NULL OR a.ended_at > $1 OR a.started_at >= $1 OR a.created_at >= $1)
), retry_links AS (
    SELECT a.*, link.predecessor, coalesce(link.candidates, 0) AS retry_candidates
    FROM observed_attempts a
    -- Crash recovery records the predecessor directly. Ordinary retries can
    -- only be attributed when the eligible predecessor is unique.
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
), attempt_evidence AS (
    SELECT a.*,
           coalesce(prior.verdict = 'return' AND basis.criteria = old.criteria, false) AS returned,
           coalesce(basis.criteria = predecessor_basis.criteria AND
               ((p.status = 'failed' AND p.started_at IS NOT NULL)
               OR (p.run_outcome = 'superseded' AND p.run_end <= a.onset) OR failed.present), false) AS failed_predecessor,
           coalesce(p.conflicting_run, false) AS conflicting_predecessor
    FROM retry_links a
    LEFT JOIN part_basis basis ON (basis.task_id, basis.part, basis.plan_rev) = (a.task_id, a.part, a.plan_rev)
    LEFT JOIN LATERAL (
        SELECT q.plan_rev, d.verdict
        FROM review_request q
        LEFT JOIN decision d ON d.request_id = q.id AND d.decided_at BETWEEN q.requested_at AND a.onset
        WHERE q.task_id = a.task_id AND q.part = a.part AND q.requested_at < a.onset
          AND q.id IS DISTINCT FROM a.request_id
        ORDER BY q.requested_at DESC, q.id DESC LIMIT 1
    ) prior ON true
    LEFT JOIN part_basis old ON (old.task_id, old.part, old.plan_rev) = (a.task_id, a.part, prior.plan_rev)
    LEFT JOIN dispatch_runs p ON p.id = a.predecessor AND a.retry_candidates = 1
    LEFT JOIN part_basis predecessor_basis ON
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
           greatest(0, extract(epoch FROM least(ended_at, $2) - greatest(started_at, $1))) AS seconds
    FROM attempt_evidence
), gate_endpoints AS (
    SELECT r.requested_at, least(d.decided_at, t.closed_at) AS finished_at, successor.requested_at AS superseded_at
    FROM review_request r JOIN project_tasks p USING (task_id)
    JOIN task t ON t.id = r.task_id
    LEFT JOIN decision d ON d.request_id = r.id AND d.decided_at <= $2
    LEFT JOIN LATERAL (
        SELECT q.requested_at FROM review_request q
        WHERE q.task_id = r.task_id AND q.part = r.part AND q.id > r.id AND q.requested_at <= $2
        ORDER BY q.id LIMIT 1
    ) successor ON true
    WHERE r.part IS NOT NULL AND r.requested_at >= $1 AND r.requested_at < $2
), gates AS (
    SELECT CASE
             WHEN finished_at < requested_at OR superseded_at < requested_at THEN 'unknown'
             WHEN superseded_at IS NOT NULL AND (finished_at IS NULL OR superseded_at < finished_at) THEN 'unknown'
             WHEN finished_at IS NULL OR finished_at > $2 THEN 'unresolved'
             ELSE 'measured'
           END AS state,
           extract(epoch FROM finished_at - requested_at) AS seconds
    FROM gate_endpoints
), rework_summary AS (
    SELECT sum(seconds) FILTER (WHERE state = 'measured')::double precision AS seconds,
           count(*) AS attempts, count(*) FILTER (WHERE state = 'measured') AS measured,
           count(*) FILTER (WHERE state = 'unresolved') AS unresolved,
           count(*) FILTER (WHERE state = 'unknown') AS unknown
    FROM rework
), gate_summary AS (
    SELECT sum(seconds) FILTER (WHERE state = 'measured')::double precision AS seconds,
           count(*) FILTER (WHERE state = 'measured') AS measured,
           count(*) FILTER (WHERE state = 'unresolved') AS unresolved,
           count(*) FILTER (WHERE state = 'unknown') AS unknown
    FROM gates
)
SELECT r.seconds, r.attempts, r.measured, r.unresolved, r.unknown, g.seconds, g.measured, g.unresolved, g.unknown
FROM rework_summary r CROSS JOIN gate_summary g
`
