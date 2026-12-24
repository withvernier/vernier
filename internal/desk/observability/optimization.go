package observability

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/metricsdb"
)

// Reports reads Desk and telemetry data through the same database handle.
// Its zero value returns empty reports for a Desk without a database.
type Reports struct {
	db        dbgen.DBTX
	q         *dbgen.Queries
	mq        *metricsdb.Queries
	readState func(context.Context) (json.RawMessage, error)
	codes     L4Codes
}

// NewReports binds the generated queries to Desk's authoritative state reader.
func NewReports(db dbgen.DBTX, readState func(context.Context) (json.RawMessage, error), codes L4Codes) Reports {
	return Reports{db: db, q: dbgen.New(db), mq: metricsdb.New(db), readState: readState, codes: codes}
}

// Optimization joins the profile, skill and lifecycle reports for the requested window.
func (reports Reports) Optimization(ctx context.Context, windowLabel string, since, now time.Time, curSHA string) (OptimizationMetricsResponse, error) {
	var err error
	resp := OptimizationMetricsResponse{
		Window:            windowLabel,
		From:              since.Format(time.RFC3339),
		To:                now.Format(time.RFC3339),
		CurrentSkillSHA:   curSHA,
		GeneratedAt:       now.Format(time.RFC3339),
		TelemetryCoverage: "no_runs",
		RunnerEconomics:   []RunnerEconomicsRow{},
		TopFriction:       []FrictionRow{},
		TopPathContention: []PathContentionRow{},
		SkillVersions:     []SkillVersionRow{},
	}
	if reports.mq == nil {
		return resp, nil
	}
	mq := reports.mq
	if resp.FirstPassYield, err = loadFirstPassYield(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.CycleTime, err = loadCycleTimeBreakdown(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.RunnerEconomics, err = loadRunnerEconomics(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	resp.TelemetryCoverage, resp.TelemetryCoveragePct = computeTelemetryCoverage(resp.RunnerEconomics)
	if resp.FrictionSummary, resp.TopFriction, err = loadFrictionStats(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.TopPathContention, err = loadPathContention(ctx, mq, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.SkillVersions, err = loadSkillVersionComparison(ctx, mq, since, curSHA); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.ReturnCodes, resp.StageLatencies, err = reports.Lifecycle(ctx, since); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.TokenWasteBreakdown, err = loadTokenWasteBreakdown(ctx, reports.db, since, now); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.WaveEconomics, err = loadWaveEconomics(ctx, reports.db, since, now); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	if resp.Attention, err = loadAttentionMetrics(ctx, reports.db, since, now); err != nil {
		return OptimizationMetricsResponse{}, err
	}
	return resp, nil
}

func loadFirstPassYield(ctx context.Context, mq *metricsdb.Queries, since time.Time) (FirstPassYieldStats, error) {
	fpy, err := mq.MetricsFirstPassYieldWindow(ctx, since)
	if err != nil {
		return FirstPassYieldStats{}, err
	}
	disp, err := mq.MetricsDispatchSummaryWindow(ctx, since)
	if err != nil {
		return FirstPassYieldStats{}, err
	}
	out := FirstPassYieldStats{
		TotalPartsDecided:  fpy.TotalPartsDecided,
		FirstPassApproved:  fpy.FirstPassApproved,
		ReturnedFirstPass:  fpy.ReturnedFirstPass,
		FirstPassYieldPct:  pctRatio(fpy.FirstPassApproved, fpy.TotalPartsDecided),
		DispatchesTotal:    disp.Total,
		DispatchesComplete: disp.Completed,
		DispatchesFailed:   disp.Failed,
		DispatchesActive:   disp.Active,
		DispatchSuccessPct: pctRatio(disp.Completed, disp.Completed+disp.Failed),
	}
	return out, nil
}

func loadCycleTimeBreakdown(ctx context.Context, mq *metricsdb.Queries, since time.Time) (CycleTimeBreakdown, error) {
	qRow, err := mq.MetricsCycleTimeQueueWindow(ctx, since)
	if err != nil {
		return CycleTimeBreakdown{}, err
	}
	aRow, err := mq.MetricsCycleTimeAgentWindow(ctx, since)
	if err != nil {
		return CycleTimeBreakdown{}, err
	}
	eRow, err := mq.MetricsCycleTimeEvalWindow(ctx, since)
	if err != nil {
		return CycleTimeBreakdown{}, err
	}
	hRow, err := mq.MetricsCycleTimeHumanWindow(ctx, since)
	if err != nil {
		return CycleTimeBreakdown{}, err
	}
	out := CycleTimeBreakdown{
		Queue: CycleTimePhaseStats{Samples: qRow.Samples, AvgMS: qRow.AvgMs, P50MS: qRow.P50Ms, P95MS: qRow.P95Ms},
		Agent: CycleTimePhaseStats{Samples: aRow.Samples, AvgMS: aRow.AvgMs, P50MS: aRow.P50Ms, P95MS: aRow.P95Ms},
		Eval:  CycleTimePhaseStats{Samples: eRow.Samples, AvgMS: eRow.AvgMs, P50MS: eRow.P50Ms, P95MS: eRow.P95Ms},
		Human: CycleTimePhaseStats{Samples: hRow.Samples, AvgMS: hRow.AvgMs, P50MS: hRow.P50Ms, P95MS: hRow.P95Ms},
	}
	out.TotalAvgMS = out.Queue.AvgMS + out.Agent.AvgMS + out.Eval.AvgMS + out.Human.AvgMS
	return out, nil
}

func loadRunnerEconomics(ctx context.Context, mq *metricsdb.Queries, since time.Time) ([]RunnerEconomicsRow, error) {
	telRows, err := mq.MetricsTelemetryByProfileWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	dispRows, err := mq.MetricsDispatchesByProfileWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	return runnerEconomics(telRows, dispRows), nil
}

func runnerEconomics(telRows []metricsdb.MetricsTelemetryByProfileWindowRow, dispRows []metricsdb.MetricsDispatchesByProfileWindowRow) []RunnerEconomicsRow {
	byProfile := make(map[string]*RunnerEconomicsRow)
	ensure := func(name string) *RunnerEconomicsRow {
		if r, ok := byProfile[name]; ok {
			return r
		}
		r := &RunnerEconomicsRow{RunnerProfile: name}
		byProfile[name] = r
		return r
	}
	for _, t := range telRows {
		r := ensure(t.RunnerProfile)
		r.TelemetryRuns = t.TelemetryRuns
		r.TelemetryWithTokens = t.TelemetryWithTokens
		r.TokensIn = t.TokensIn
		r.TokensOut = t.TokensOut
		r.CachedTokens = t.CachedTokens
		r.ThinkingTokens = t.ThinkingTokens
		r.CostUSD = RoundUSD(t.CostUsd)
		r.AvgDurationMS = t.AvgDurationMs
		r.BlindEdits = t.BlindEdits
		r.DeniedActions = t.DeniedActions
		r.TestRuns = t.TestRuns
		r.EditFailLoops = t.EditFailLoops
		r.UntestedRuns = t.UntestedRuns
		r.AutoCompactions = t.AutoCompactions
		r.RotAborts = t.RotAborts
	}
	for _, d := range dispRows {
		r := ensure(d.RunnerProfile)
		r.DispatchesTotal = d.Total
		r.DispatchesStarted = d.Started
		r.Completed = d.Completed
		r.Failed = d.Failed
		r.Stopped = d.Stopped
		r.Interrupted = d.InterruptedByRestart
		r.Active = d.Active
	}
	out := make([]RunnerEconomicsRow, 0, len(byProfile))
	for _, r := range byProfile {
		r.Runs = r.DispatchesTotal
		covDenom := telemetryCoverageDenominator(*r)
		r.TelemetryCoveragePct = pctRatio(r.TelemetryWithTokens, covDenom)
		denom := max(r.TokensIn, r.CachedTokens)
		r.CacheHitRatioPct = pctRatio(r.CachedTokens, denom)
		if r.Completed > 0 && r.CostUSD > 0 {
			r.CostPerCompletedUSD = RoundUSD(r.CostUSD / float64(r.Completed))
		}
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b RunnerEconomicsRow) int {
		if a.CostUSD != b.CostUSD {
			if a.CostUSD > b.CostUSD {
				return -1
			}
			return 1
		}
		aVol, bVol := max(a.Runs, a.TelemetryRuns), max(b.Runs, b.TelemetryRuns)
		if aVol != bVol {
			if aVol > bVol {
				return -1
			}
			return 1
		}
		return strings.Compare(a.RunnerProfile, b.RunnerProfile)
	})
	return out
}

func telemetryCoverageDenominator(r RunnerEconomicsRow) int64 {
	if d := max(r.DispatchesStarted, r.TelemetryRuns); d > 0 {
		return d
	}
	return r.DispatchesTotal
}

func computeTelemetryCoverage(rows []RunnerEconomicsRow) (string, float64) {
	var totalDenom, totalWithTokens int64
	for _, r := range rows {
		totalDenom += telemetryCoverageDenominator(r)
		totalWithTokens += r.TelemetryWithTokens
	}
	if totalDenom == 0 {
		return "no_runs", 0
	}
	if totalWithTokens == 0 {
		return "none", 0
	}
	pct := pctRatio(totalWithTokens, totalDenom)
	if totalWithTokens >= totalDenom {
		return "complete", 100
	}
	return "partial", pct
}

func loadFrictionStats(ctx context.Context, mq *metricsdb.Queries, since time.Time) (FrictionSummary, []FrictionRow, error) {
	sumRow, err := mq.MetricsFrictionSummaryWindow(ctx, since)
	if err != nil {
		return FrictionSummary{}, nil, err
	}
	topRows, err := mq.MetricsTopFrictionWindow(ctx, since)
	if err != nil {
		return FrictionSummary{}, nil, err
	}
	summary := FrictionSummary{
		TotalEvents:       sumRow.TotalEvents,
		FirstErrorEvents:  sumRow.FirstErrorEvents,
		ContextBytesTotal: sumRow.ContextBytesTotal,
	}
	top := make([]FrictionRow, 0, len(topRows))
	for _, r := range topRows {
		top = append(top, FrictionRow{
			Kind:             r.Kind,
			Code:             r.Code,
			Target:           r.Target,
			Events:           r.Events,
			FirstErrorEvents: r.FirstErrorEvents,
			AvgDurationMS:    r.AvgDurationMs,
			TotalBytes:       r.TotalBytes,
		})
	}
	return summary, top, nil
}

func loadPathContention(ctx context.Context, mq *metricsdb.Queries, since time.Time) ([]PathContentionRow, error) {
	rows, err := mq.MetricsTopPathContentionWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	out := make([]PathContentionRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, PathContentionRow{
			Path:             r.Path,
			Dispatches:       r.Dispatches,
			Tasks:            r.Tasks,
			FailedDispatches: r.FailedDispatches,
		})
	}
	return out, nil
}

func loadSkillVersionComparison(ctx context.Context, mq *metricsdb.Queries, since time.Time, curSHA string) ([]SkillVersionRow, error) {
	dispRows, err := mq.MetricsSkillVersionDispatchesWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	telRows, err := mq.MetricsSkillVersionTelemetryWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	frRows, err := mq.MetricsSkillVersionFrictionWindow(ctx, since)
	if err != nil {
		return nil, err
	}
	return skillVersionComparison(dispRows, telRows, frRows, curSHA), nil
}

func skillVersionComparison(
	dispRows []metricsdb.MetricsSkillVersionDispatchesWindowRow,
	telRows []metricsdb.MetricsSkillVersionTelemetryWindowRow,
	frRows []metricsdb.MetricsSkillVersionFrictionWindowRow,
	curSHA string,
) []SkillVersionRow {
	type acc struct {
		row      SkillVersionRow
		lastSeen time.Time
	}
	bySHA := make(map[string]*acc)
	ensure := func(sha string, ts time.Time) *acc {
		entry, ok := bySHA[sha]
		if !ok {
			entry = &acc{
				row: SkillVersionRow{
					SkillSHA:      sha,
					SkillSHAShort: ShortSkillSHA(sha),
					IsCurrent:     curSHA != "" && sha == curSHA,
				},
			}
			bySHA[sha] = entry
		}
		if ts.After(entry.lastSeen) {
			entry.lastSeen = ts
		}
		return entry
	}
	for _, d := range dispRows {
		e := ensure(d.SkillSha, d.LastSeenAt)
		e.row.Dispatches = d.Dispatches
		e.row.Completed = d.Completed
		e.row.Failed = d.Failed
	}
	for _, t := range telRows {
		e := ensure(t.SkillSha, t.LastSeenAt)
		e.row.Runs = t.Runs
		e.row.TokensIn = t.TokensIn
		e.row.TokensOut = t.TokensOut
		e.row.CachedTokens = t.CachedTokens
		e.row.CostUSD = RoundUSD(t.CostUsd)
		e.row.AvgDurationMS = t.AvgDurationMs
	}
	for _, f := range frRows {
		e := ensure(f.SkillSha, f.LastSeenAt)
		e.row.FrictionEvents = f.FrictionEvents
		e.row.FirstErrorEvents = f.FirstErrorEvents
	}
	out := make([]SkillVersionRow, 0, len(bySHA))
	for _, e := range bySHA {
		e.row.SuccessRatePct = pctRatio(e.row.Completed, e.row.Completed+e.row.Failed)
		if !e.lastSeen.IsZero() {
			e.row.LastSeenAt = e.lastSeen.UTC().Format(time.RFC3339)
		}
		out = append(out, e.row)
	}
	slices.SortFunc(out, func(a, b SkillVersionRow) int {
		if a.IsCurrent != b.IsCurrent {
			if a.IsCurrent {
				return -1
			}
			return 1
		}
		if a.LastSeenAt != b.LastSeenAt {
			return strings.Compare(b.LastSeenAt, a.LastSeenAt)
		}
		return strings.Compare(a.SkillSHA, b.SkillSHA)
	})
	return out
}

// ShortSkillSHA formats the skill ID for reports and metric labels.
func ShortSkillSHA(sha string) string {
	s := strings.TrimSpace(sha)
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

func pctRatio(num, denom int64) float64 {
	if denom <= 0 || num <= 0 {
		return 0
	}
	v := (float64(num) / float64(denom)) * 100.0
	if v > 100 {
		v = 100
	}
	return math.Round(v*100) / 100
}
