package observability

import (
	"cmp"
	"context"
	"encoding/json"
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
	ClosedAt   time.Time `json:"closed_at"`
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
			a.addWait("decision_gate", gate.decisionGateWait(a.window.end))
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

func loadWaveEconomics(ctx context.Context, db dbgen.DBTX, since, cutoff time.Time) (*WaveEconomicsReport, error) {
	row, err := dbgen.New(db).LoadWaveEconomicsFacts(ctx, dbgen.LoadWaveEconomicsFactsParams{
		Since:  since,
		Cutoff: cutoff,
	})
	if err != nil {
		return nil, fmt.Errorf("load wave economics: %w", err)
	}
	var facts waveFacts
	if err := json.Unmarshal(row.Attempts, &facts.Attempts); err != nil {
		return nil, fmt.Errorf("decode wave economics attempts: %w", err)
	}
	if err := json.Unmarshal(row.Checks, &facts.Checks); err != nil {
		return nil, fmt.Errorf("decode wave economics checks: %w", err)
	}
	if err := json.Unmarshal(row.Gates, &facts.Gates); err != nil {
		return nil, fmt.Errorf("decode wave economics gates: %w", err)
	}
	return computeWaveEconomics(facts, waveInterval{since, cutoff}), nil
}
