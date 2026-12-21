package transaction

import (
	"context"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
)

// AgentTelemetrySnapshot aggregates objective shift-window agent and code verification outcomes.
type AgentTelemetrySnapshot struct {
	DelegatedDecisions int
	OverriddenCount    int
	SubmittedRuns      int
	ReturnedDecisions  int
	EvalFailures       int
	TestGuardFindings  int
	SpecTestConflicts  int
}

// LoadLiveHedwigSignals loads objective agent and code reliability signals for the active shift window.
// Empty history or query errors return neutral zeroed signals to avoid false-positive gate blocks.
func LoadLiveHedwigSignals(ctx context.Context, q *dbgen.Queries, currentLevel string, now time.Time) coord.HedwigSignals {
	return loadLiveHedwigSignals(ctx, q, currentLevel, now)
}

func loadLiveHedwigSignals(ctx context.Context, q *dbgen.Queries, currentLevel string, now time.Time) coord.HedwigSignals {
	level, ok := coord.NormalizeControlLevel(currentLevel)
	if !ok {
		level = coord.ControlLevelA0
	}
	if q == nil {
		return coord.HedwigSignals{CurrentLevel: level}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	since := now.Add(-coord.HedwigReliabilityWindow)

	var snap AgentTelemetrySnapshot
	if rows, err := q.ActivityListReturnedDecisions(ctx, dbgen.ActivityListReturnedDecisionsParams{
		SinceTs: since,
		UntilTs: now,
	}); err == nil {
		snap.ReturnedDecisions = len(rows)
	}
	if rows, err := q.ActivityListTestGuardFailures(ctx, dbgen.ActivityListTestGuardFailuresParams{
		SinceTs: since,
		UntilTs: now,
	}); err == nil {
		for _, r := range rows {
			if !r.Waived {
				snap.TestGuardFindings++
			}
		}
	}
	if rows, err := q.ActivityListFailedDispatches(ctx, dbgen.ActivityListFailedDispatchesParams{
		SinceTs: since,
		UntilTs: now,
	}); err == nil {
		for _, r := range rows {
			if r.Status == "failed" || r.Status == "stalled" {
				snap.EvalFailures++
			}
		}
	}
	if rows, err := q.FrictionListReports(ctx, dbgen.FrictionListReportsParams{
		StatusFilter:   "open",
		CategoryFilter: "spec_test_conflict",
		RowLimit:       50,
	}); err == nil {
		for _, r := range rows {
			if !r.CreatedAt.Before(since) {
				snap.SpecTestConflicts++
			}
		}
	}
	if rows, err := q.ActivityListWorkRuns(ctx, dbgen.ActivityListWorkRunsParams{
		SinceTs: since,
		UntilTs: now,
	}); err == nil {
		for _, r := range rows {
			if r.Status == "submitted" {
				snap.SubmittedRuns++
			}
		}
	}
	if cal, err := q.AutonomyCalibrationCounts(ctx); err == nil {
		snap.DelegatedDecisions = int(cal.DelegatedCount)
		snap.OverriddenCount = int(cal.OverrideCount)
	}
	return buildHedwigSignalsFromAgentTelemetry(level, snap)
}

func buildHedwigSignalsFromAgentTelemetry(currentLevel string, snap AgentTelemetrySnapshot) coord.HedwigSignals {
	level, ok := coord.NormalizeControlLevel(currentLevel)
	if !ok {
		level = coord.ControlLevelA0
	}
	returns := max(0, snap.ReturnedDecisions)
	submitted := max(0, snap.SubmittedRuns)
	delegated := max(0, snap.DelegatedDecisions)
	overridden := max(0, snap.OverriddenCount)
	evalFailures := max(0, snap.EvalFailures)
	tgFindings := max(0, snap.TestGuardFindings)
	specConflicts := max(0, snap.SpecTestConflicts)

	recentDecisions := max(delegated, submitted+returns)
	cleanStreak := 0
	if returns == 0 && overridden == 0 && evalFailures == 0 && tgFindings == 0 && specConflicts == 0 {
		cleanStreak = recentDecisions
	}
	return coord.HedwigSignals{
		CurrentLevel:      level,
		RecentDecisions:   recentDecisions,
		RecentReturns:     returns,
		EvalFailures:      evalFailures,
		TestGuardFindings: tgFindings,
		SpecTestConflicts: specConflicts,
		CleanStreak:       cleanStreak,
	}
}
