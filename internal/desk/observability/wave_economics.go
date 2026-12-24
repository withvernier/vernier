package observability

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"vernier/internal/desk/dbgen"
)

// WaveEconomicsReport covers the Desk window, including attempts with no recorded wave.
type WaveEconomicsReport struct {
	Cutoff time.Time `json:"cutoff"`
	WaveEconomicsMetrics
	ByWave []WaveEconomicsWave `json:"by_wave,omitempty"`
}

type WaveEconomicsWave struct {
	Project string `json:"project"`
	WaveID  string `json:"wave_id"`
	WaveEconomicsMetrics
}

type WaveEconomicsMetrics struct {
	AgentComputeTime        float64                   `json:"agent_compute_time" doc:"Observed agent-seconds"`
	ActiveWallTime          float64                   `json:"active_wall_time" doc:"Union of observed runner intervals in seconds"`
	AcceptedAgentTime       float64                   `json:"accepted_agent_time"`
	UsefulParallelismGain   *float64                  `json:"useful_parallelism_gain"`
	ReworkTime              float64                   `json:"rework_time"`
	WasteRatio              *float64                  `json:"waste_ratio"`
	PendingAgentTime        float64                   `json:"pending_agent_time"`
	UnknownOutcomeAgentTime float64                   `json:"unknown_outcome_agent_time"`
	VerificationTime        WaveVerificationTime      `json:"verification_time"`
	PipelineWaitingTime     WavePipelineWaitingTime   `json:"pipeline_waiting_time"`
	HumanTouchpoints        map[string]map[string]int `json:"human_touchpoints" doc:"Distinct gates by kind and workflow outcome"`
	AutonomyLeverage        []WaveAutonomyCohort      `json:"autonomy_leverage"`
	Coverage                WaveEconomicsCoverage     `json:"coverage"`
}

type WaveVerificationTime struct {
	RecordedSeconds *float64 `json:"recorded_seconds" doc:"Reported verifier consumption for artifact-bound check outcomes recorded in the window"`
	ElapsedSeconds  *float64 `json:"elapsed_seconds" doc:"Union of checks with observed start and finish"`
	Passed          int      `json:"passed"`
	Failed          int      `json:"failed"`
}

type WavePipelineWaitingTime struct {
	UnionSeconds *float64           `json:"union_seconds" doc:"Union across tracked parts for observed blocker intervals"`
	ByReason     map[string]float64 `json:"by_reason" doc:"Union per reason in seconds; reasons may overlap"`
}

type WaveAutonomyCohort struct {
	GateKind           string   `json:"gate_kind"`
	RiskClass          string   `json:"risk_class"`
	Policy             string   `json:"policy"`
	Automated          int      `json:"automated"`
	EligibleResolved   int      `json:"eligible_resolved"`
	MandatoryHuman     int      `json:"mandatory_human"`
	Unresolved         int      `json:"unresolved"`
	UnknownEligibility int      `json:"unknown_eligibility"`
	Share              *float64 `json:"share"`
}

type WaveEconomicsCoverage struct {
	State                    string   `json:"state"`
	Attempts                 int      `json:"attempts"`
	AttemptsWithRunnerBounds int      `json:"attempts_with_runner_bounds"`
	AttemptsWithoutWave      int      `json:"attempts_without_wave"`
	AttemptsWithOutcome      int      `json:"attempts_with_outcome"`
	ChecksWithoutArtifact    int      `json:"checks_without_artifact"`
	ChecksWithoutBounds      int      `json:"checks_without_bounds"`
	GatesWithoutPolicy       int      `json:"gates_without_policy"`
	SourceGaps               []string `json:"source_gaps"`
}

type waveInterval struct{ start, end time.Time }

func (i waveInterval) valid() bool {
	return !i.start.IsZero() && !i.end.IsZero() && !i.end.Before(i.start)
}

func (i waveInterval) clip(window waveInterval) waveInterval {
	if i.start.Before(window.start) {
		i.start = window.start
	}
	if i.end.After(window.end) {
		i.end = window.end
	}
	return i
}

func (i waveInterval) seconds() float64 {
	return i.end.Sub(i.start).Seconds()
}

// waveUnionSeconds takes ownership of the supplied intervals.
func waveUnionSeconds(intervals []waveInterval) float64 {
	if len(intervals) == 0 {
		return 0
	}
	slices.SortFunc(intervals, func(a, b waveInterval) int { return a.start.Compare(b.start) })
	current := intervals[0]
	var seconds float64
	for _, next := range intervals[1:] {
		if next.start.After(current.end) {
			seconds += current.seconds()
			current = next
		} else if next.end.After(current.end) {
			current.end = next.end
		}
	}
	return seconds + current.seconds()
}

func waveRatio(numerator, denominator float64) *float64 {
	if denominator <= 0 {
		return nil
	}
	value := numerator / denominator
	return &value
}

type waveScope struct {
	Project string `json:"project"`
	WaveID  string `json:"wave_id"`
}

type waveAttempt struct {
	waveScope
	ID             string    `json:"id"`
	Created        time.Time `json:"created"`
	Start          time.Time `json:"start"`
	End            time.Time `json:"end"`
	Outcome        string    `json:"outcome"`
	Rework         bool      `json:"rework"`
	QueuedOnCreate bool      `json:"queued_on_create"`
}

type waveCheck struct {
	waveScope
	ID         int64     `json:"id"`
	Tree       string    `json:"tree"`
	Observed   time.Time `json:"observed"`
	DurationMS int64     `json:"duration_ms"`
	Passed     bool      `json:"passed"`
	interval   waveInterval
}

type waveGate struct {
	waveScope
	Task       string    `json:"task"`
	Part       string    `json:"part"`
	Revision   string    `json:"revision"`
	Kind       string    `json:"kind"`
	Risk       string    `json:"risk"`
	Policy     string    `json:"policy"`
	Action     string    `json:"action"`
	Outcome    string    `json:"outcome"`
	Opened     time.Time `json:"opened"`
	Actionable time.Time `json:"actionable"`
	Resolved   time.Time `json:"resolved"`
	Superseded time.Time `json:"superseded"`
}

type waveFacts struct {
	Attempts []waveAttempt
	Checks   []waveCheck
	Gates    []waveGate
}

type waveAccumulator struct {
	WaveEconomicsMetrics
	window             waveInterval
	running, verifying []waveInterval
	waiting            map[string][]waveInterval
	wasted             float64
}

func newWaveAccumulator(window waveInterval) *waveAccumulator {
	return &waveAccumulator{
		window: window, waiting: make(map[string][]waveInterval),
		WaveEconomicsMetrics: WaveEconomicsMetrics{
			Coverage: WaveEconomicsCoverage{State: "partial", SourceGaps: []string{
				"runner_wait_transitions", "verifier_start_finish_transitions",
				"dependency_dispatch_readiness_verification_queue_integration_delivery_transitions",
				"gate_policy_and_lineage_for_unaudited_decisions",
				"history_of_mutable_audit_rows",
			}},
			HumanTouchpoints:    make(map[string]map[string]int),
			AutonomyLeverage:    []WaveAutonomyCohort{},
			PipelineWaitingTime: WavePipelineWaitingTime{ByReason: make(map[string]float64)},
		},
	}
}

func (a *waveAccumulator) addWait(reason string, interval waveInterval) {
	if interval.valid() {
		if clipped := interval.clip(a.window); clipped.seconds() > 0 {
			a.waiting[reason] = append(a.waiting[reason], clipped)
		}
	}
}

func (a *waveAccumulator) addAttempt(attempt waveAttempt) {
	a.Coverage.Attempts++
	if attempt.WaveID == "" {
		a.Coverage.AttemptsWithoutWave++
	}
	if attempt.QueuedOnCreate {
		a.addWait("dispatch", waveInterval{attempt.Created, attempt.Start})
	}
	interval := waveInterval{attempt.Start, attempt.End}
	if !interval.valid() || attempt.Start.Before(attempt.Created) {
		return
	}
	a.Coverage.AttemptsWithRunnerBounds++
	interval = interval.clip(a.window)
	if interval.seconds() <= 0 {
		return
	}
	a.running = append(a.running, interval)
	seconds := interval.seconds()
	a.AgentComputeTime += seconds
	switch attempt.Outcome {
	case "accepted":
		a.Coverage.AttemptsWithOutcome++
		a.AcceptedAgentTime += seconds
	case "discarded":
		a.Coverage.AttemptsWithOutcome++
		a.wasted += seconds
	case "pending":
		a.PendingAgentTime += seconds
	default:
		a.UnknownOutcomeAgentTime += seconds
	}
	if attempt.Rework {
		a.ReworkTime += seconds
	}
}

func (a *waveAccumulator) addCheck(check waveCheck) {
	if check.Tree == "" {
		a.Coverage.ChecksWithoutArtifact++
		return
	}
	seconds := float64(check.DurationMS) / 1000
	if check.interval.valid() {
		clipped := check.interval.clip(a.window)
		seconds = clipped.seconds()
		if seconds <= 0 {
			return
		}
		a.verifying = append(a.verifying, clipped)
	} else {
		a.Coverage.ChecksWithoutBounds++
	}
	if check.Passed {
		a.VerificationTime.Passed++
	} else {
		a.VerificationTime.Failed++
	}
	if a.VerificationTime.RecordedSeconds == nil {
		a.VerificationTime.RecordedSeconds = new(float64)
	}
	*a.VerificationTime.RecordedSeconds += seconds
}

type waveGateKey struct {
	project                    string
	task, part, revision, kind string
}
type waveCohortKey struct{ kind, risk, policy string }

func (g waveGate) requiresHuman() bool {
	return g.Action == "escalated" || g.Action == "audit_sample"
}

func (a *waveAccumulator) addGates(gates []waveGate) {
	latest := make(map[waveGateKey]waveGate)
	human := make(map[waveGateKey]bool)
	for _, gate := range gates {
		if gate.requiresHuman() && gate.Kind == "A2" {
			end := a.window.end
			for _, boundary := range []time.Time{gate.Resolved, gate.Superseded} {
				if !boundary.IsZero() && boundary.Before(end) {
					end = boundary
				}
			}
			start := gate.Opened
			if gate.Actionable.After(start) {
				start = gate.Actionable
			}
			a.addWait("decision_gate", waveInterval{start, end})
		}
		if gate.Opened.Before(a.window.start) || gate.Opened.After(a.window.end) {
			continue
		}
		key := waveGateKey{gate.Project, gate.Task, gate.Part, gate.Revision, gate.Kind}
		// The query orders snapshots by workflow transition and stable request ID.
		latest[key] = gate
		human[key] = human[key] || gate.requiresHuman()
	}
	cohorts := make(map[waveCohortKey]*WaveAutonomyCohort)
	for key, gate := range latest {
		if human[key] {
			if a.HumanTouchpoints[gate.Kind] == nil {
				a.HumanTouchpoints[gate.Kind] = make(map[string]int)
			}
			a.HumanTouchpoints[gate.Kind][gate.Outcome]++
		}
		bucket := waveCohortKey{gate.Kind, gate.Risk, gate.Policy}
		cohort := cohorts[bucket]
		if cohort == nil {
			cohort = &WaveAutonomyCohort{GateKind: gate.Kind, RiskClass: gate.Risk, Policy: gate.Policy}
			cohorts[bucket] = cohort
		}
		a.addGateToCohort(cohort, gate)
	}
	for _, cohort := range cohorts {
		cohort.Share = waveRatio(float64(cohort.Automated), float64(cohort.EligibleResolved))
		a.AutonomyLeverage = append(a.AutonomyLeverage, *cohort)
	}
	slices.SortFunc(a.AutonomyLeverage, func(x, y WaveAutonomyCohort) int {
		return cmp.Or(cmp.Compare(x.GateKind, y.GateKind), cmp.Compare(x.RiskClass, y.RiskClass), cmp.Compare(x.Policy, y.Policy))
	})
}

func (a *waveAccumulator) addGateToCohort(cohort *WaveAutonomyCohort, gate waveGate) {
	if gate.Outcome == "unresolved" {
		cohort.Unresolved++
	}
	switch {
	case gate.Action == "escalated":
		cohort.MandatoryHuman++
	case gate.Policy == "" || gate.Risk == "" || gate.Action == "":
		a.Coverage.GatesWithoutPolicy++
		cohort.UnknownEligibility++
	case gate.Action == "auto_accept" && gate.Outcome == "approve",
		gate.Action == "auto_merged" && gate.Outcome == "merged":
		cohort.Automated++
		cohort.EligibleResolved++
	case gate.Action == "audit_sample" && (gate.Outcome == "approve" || gate.Outcome == "return"),
		gate.Outcome == "vetoed" || gate.Outcome == "reverted" || gate.Outcome == "overridden":
		cohort.EligibleResolved++
	}
}

func (a *waveAccumulator) finish() WaveEconomicsMetrics {
	a.ActiveWallTime = waveUnionSeconds(a.running)
	a.UsefulParallelismGain = waveRatio(a.AcceptedAgentTime, a.ActiveWallTime)
	a.WasteRatio = waveRatio(a.wasted, a.AgentComputeTime)
	if len(a.verifying) > 0 {
		seconds := waveUnionSeconds(a.verifying)
		a.VerificationTime.ElapsedSeconds = &seconds
	}
	var allWaits []waveInterval
	for reason, intervals := range a.waiting {
		a.PipelineWaitingTime.ByReason[reason] = waveUnionSeconds(intervals)
		allWaits = append(allWaits, intervals...)
	}
	if len(allWaits) > 0 {
		seconds := waveUnionSeconds(allWaits)
		a.PipelineWaitingTime.UnionSeconds = &seconds
	}
	return a.WaveEconomicsMetrics
}

func computeWaveEconomics(facts waveFacts, window waveInterval) *WaveEconomicsReport {
	if len(facts.Attempts)+len(facts.Checks)+len(facts.Gates) == 0 {
		return nil
	}
	total := newWaveAccumulator(window)
	byWave := make(map[waveScope]*waveAccumulator)
	scoped := func(scope waveScope) *waveAccumulator {
		if scope.WaveID == "" {
			return nil
		}
		if byWave[scope] == nil {
			byWave[scope] = newWaveAccumulator(window)
		}
		return byWave[scope]
	}
	seenAttempts := make(map[string]bool)
	for _, attempt := range facts.Attempts {
		if seenAttempts[attempt.ID] {
			continue
		}
		seenAttempts[attempt.ID] = true
		total.addAttempt(attempt)
		if a := scoped(attempt.waveScope); a != nil {
			a.addAttempt(attempt)
		}
	}
	seenChecks := make(map[int64]bool)
	for _, check := range facts.Checks {
		if seenChecks[check.ID] || (!check.interval.valid() &&
			(check.Observed.Before(window.start) || check.Observed.After(window.end))) {
			continue
		}
		seenChecks[check.ID] = true
		total.addCheck(check)
		if a := scoped(check.waveScope); a != nil {
			a.addCheck(check)
		}
	}
	waveGates := make(map[waveScope][]waveGate)
	for _, gate := range facts.Gates {
		if scoped(gate.waveScope) != nil {
			waveGates[gate.waveScope] = append(waveGates[gate.waveScope], gate)
		}
	}
	total.addGates(facts.Gates)
	report := &WaveEconomicsReport{Cutoff: window.end, WaveEconomicsMetrics: total.finish()}
	for scope, a := range byWave {
		a.addGates(waveGates[scope])
		report.ByWave = append(report.ByWave, WaveEconomicsWave{scope.Project, scope.WaveID, a.finish()})
	}
	slices.SortFunc(report.ByWave, func(x, y WaveEconomicsWave) int {
		return cmp.Or(cmp.Compare(x.Project, y.Project), cmp.Compare(x.WaveID, y.WaveID))
	})
	return report
}

// Use a single database snapshot and project only workflow facts. Telemetry duration
// and check observation timestamps do not establish machine start/finish boundaries.
const waveEconomicsSQL = `
WITH downstream_runs AS (
	SELECT c.run_id FROM run_check_outcome c WHERE c.observed_at >= $1 AND c.observed_at <= $2
	UNION
	SELECT w.id FROM work_run w JOIN review_request r ON r.id = w.request_id
	LEFT JOIN decision d ON d.request_id = r.id AND d.decided_at <= $2
	WHERE r.requested_at <= $2 AND (d.decided_at IS NULL OR d.decided_at >= $1 OR EXISTS (
	    SELECT FROM autonomy_audit_log l WHERE l.request_id = r.id AND l.stage = 'A4'
	      AND l.created_at <= $2 AND l.updated_at >= $1
	))
), dispatches AS (
	SELECT d.*, CASE
	    WHEN t.run_id > 0 AND d.work_run_id > 0 AND t.run_id <> d.work_run_id THEN 0
	    ELSE coalesce(nullif(d.work_run_id, 0), t.run_id, 0) END AS linked_run
	FROM coordinator_dispatch d
	LEFT JOIN run_telemetry t ON t.dispatch_id = d.id AND t.actor_kind = 'worker' AND t.created_at <= $2
	WHERE d.created_at < $2 AND (d.ended_at IS NULL OR d.ended_at >= $1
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
	WHERE w.started_at < $2 AND (w.ended_at IS NULL OR w.ended_at >= $1
	      OR w.id IN (SELECT run_id FROM downstream_runs))
	  AND (w.wave_id IS NOT NULL OR EXISTS (
	      SELECT FROM run_telemetry t WHERE t.run_id = w.id AND t.actor_kind = 'worker' AND t.created_at <= $2
	  ))
	  AND NOT EXISTS (SELECT FROM coordinator_dispatch d WHERE d.work_run_id = w.id AND d.created_at < $2)
	  AND NOT EXISTS (SELECT FROM dispatches d WHERE d.linked_run = w.id)
), attributed AS (
	SELECT a.*, w.wave_id, w.request_id, w.outcome AS run_outcome, w.ended_at AS run_end
	FROM attempts a LEFT JOIN work_run w ON w.id = a.run_id AND w.task_id = a.task_id
		AND w.part = a.part AND w.plan_rev = a.plan AND w.started_at < $2
), scopes AS (
	SELECT run_id, min(project) AS project, min(wave_id::text) AS wave_id, max(request_id) AS request_id
	FROM attributed WHERE run_id > 0
	GROUP BY run_id HAVING count(DISTINCT project) = 1
), execution AS (
	SELECT a.id, a.project, coalesce(a.wave_id::text, '') AS wave_id, a.created,
	       a.start, a."end", a.queued_on_create,
	       CASE
	           WHEN r.id IS NOT NULL AND (latest.id <> r.id OR stale.changed OR verdict.verdict = 'return')
	               THEN 'discarded'
	           WHEN r.id IS NOT NULL AND verdict.verdict = 'approve' THEN 'accepted'
	           WHEN r.id IS NOT NULL THEN 'pending'
	           WHEN a."end" <= $2 AND (a.status IN ('failed', 'stopped')
	               OR (a.run_end <= $2 AND a.run_outcome IN ('stopped', 'superseded'))) THEN 'discarded'
	           WHEN a."end" IS NULL OR a."end" > $2 THEN 'pending'
	           ELSE 'unknown'
	       END AS outcome,
	       a.corrective OR coalesce(prior.verdict = 'return', false) AS rework
	FROM attributed a
	LEFT JOIN review_request r ON r.id = a.request_id AND r.requested_at <= $2
	LEFT JOIN decision verdict ON verdict.request_id = r.id AND verdict.decided_at <= $2
	LEFT JOIN LATERAL (
	    SELECT q.id FROM review_request q WHERE q.task_id = r.task_id AND q.part = r.part
	      AND q.requested_at <= $2 ORDER BY q.id DESC LIMIT 1
	) latest ON true
	LEFT JOIN LATERAL (
	    SELECT (b.criteria, b.target_branches) IS DISTINCT FROM (old.criteria, old.target_branches) AS changed
	    FROM review_request q JOIN decision d ON d.request_id = q.id
	    JOIN part_basis old ON old.task_id = r.task_id AND old.part = r.part AND old.plan_rev = r.plan_rev
	    LEFT JOIN part_basis b ON b.task_id = q.task_id AND b.part = r.part AND b.plan_rev = q.plan_rev
	    WHERE q.task_id = r.task_id AND q.part IS NULL AND q.plan_rev > r.plan_rev
	      AND q.requested_at <= $2 AND d.verdict = 'approve' AND d.decided_at <= $2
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
	WHERE c.observed_at >= $1 AND c.observed_at <= $2
), gates AS (
	SELECT r.id AS request_id, s.project, coalesce(s.wave_id, '') AS wave_id,
	       r.task_id::text AS task, r.part, coalesce(nullif(r.commits, '{}'::jsonb)::text, r.artifact_ref) AS revision, k.kind,
	       coalesce(a.risk_tier, '') AS risk,
	       CASE WHEN a.gate_snapshot ? 'control_level' THEN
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
	       CASE WHEN k.kind = 'A2' THEN d.decided_at END AS resolved, next.requested_at AS superseded
	FROM scopes s JOIN review_request r ON r.id = s.request_id AND r.requested_at <= $2
	CROSS JOIN (VALUES ('A2'), ('A4')) AS k(kind)
	LEFT JOIN decision d ON d.request_id = r.id AND d.decided_at <= $2
	LEFT JOIN LATERAL (
	    SELECT l.action, l.status, l.risk_tier, l.autonomy_mode, l.gate_snapshot, l.created_at
	    FROM autonomy_audit_log l WHERE l.request_id = r.id AND l.stage = k.kind
	      AND l.created_at <= $2 AND l.updated_at <= $2
	    ORDER BY l.updated_at DESC, l.id DESC LIMIT 1
	) a ON true
	LEFT JOIN LATERAL (
	    SELECT q.requested_at FROM review_request q WHERE q.task_id = r.task_id AND q.part = r.part
	      AND q.id > r.id AND q.requested_at <= $2 ORDER BY q.id LIMIT 1
	) next ON true
	WHERE (k.kind = 'A2' OR a.action IS NOT NULL)
	  AND (r.requested_at >= $1 OR coalesce(d.decided_at, next.requested_at, $2) >= $1
	       OR a.created_at >= $1)
)
SELECT coalesce((SELECT jsonb_agg(to_jsonb(e) ORDER BY e.id) FROM execution e
                 WHERE (e."end" IS NULL OR e."end" >= $1)
                   AND (e.start IS DISTINCT FROM e."end" OR e.start IS NULL OR e.wave_id <> ''
                        OR e.queued_on_create OR e.outcome IN ('accepted', 'discarded'))), '[]'::jsonb),
       coalesce((SELECT jsonb_agg(to_jsonb(c) ORDER BY c.id) FROM checks c), '[]'::jsonb),
       coalesce((SELECT jsonb_agg(to_jsonb(g) ORDER BY g.opened, g.request_id) FROM gates g), '[]'::jsonb)
`

func loadWaveEconomics(ctx context.Context, db dbgen.DBTX, since, cutoff time.Time) (*WaveEconomicsReport, error) {
	var facts waveFacts
	err := db.QueryRow(ctx, waveEconomicsSQL, since, cutoff).Scan(&facts.Attempts, &facts.Checks, &facts.Gates)
	if err != nil {
		return nil, fmt.Errorf("load wave economics: %w", err)
	}
	return computeWaveEconomics(facts, waveInterval{since, cutoff}), nil
}
