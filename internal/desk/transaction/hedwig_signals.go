package transaction

import (
	"context"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
)

// loadLiveHedwigSignals loads operator decision telemetry for the active shift window on a best-effort basis.
// Empty history or query errors return neutral low-risk signals to avoid false-positive gate blocks.
func loadLiveHedwigSignals(ctx context.Context, q *dbgen.Queries, currentLevel string, now time.Time) coord.HedwigSignals {
	level, ok := coord.NormalizeControlLevel(currentLevel)
	if !ok {
		level = coord.ControlLevelA0
	}
	neutral := coord.HedwigSignals{
		CurrentLevel:    level,
		RubberStampRisk: coord.HedwigRubberStampLow,
	}
	if q == nil {
		return neutral
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	rows, err := q.ActivityListOperatorDecisions(ctx, dbgen.ActivityListOperatorDecisionsParams{
		SinceTs: now.Add(-coord.OversightShiftWindow),
		UntilTs: now,
	})
	if err != nil || len(rows) == 0 {
		return neutral
	}
	return buildHedwigSignalsFromDecisions(level, rows, now)
}

func buildHedwigSignalsFromDecisions(currentLevel string, rows []dbgen.ActivityListOperatorDecisionsRow, windowEnd time.Time) coord.HedwigSignals {
	level, ok := coord.NormalizeControlLevel(currentLevel)
	if !ok {
		level = coord.ControlLevelA0
	}
	decisions := make([]coord.OversightDecision, 0, len(rows))
	for _, r := range rows {
		decisions = append(decisions, coord.OversightDecision{
			CreatedAt: r.CreatedAt,
			DecidedAt: r.DecidedAt,
			Verdict:   r.Verdict,
		})
	}
	summary := coord.ComputeOperatorOversight(decisions, windowEnd)
	return coord.HedwigSignals{
		CurrentLevel:        level,
		RecentDecisions:     summary.DecisionsTotal,
		RecentReturns:       summary.InterventionsCount,
		CleanStreak:         summary.CleanStreak,
		MedianReviewSec:     summary.MedianReviewSec,
		RubberStampRisk:     summary.RubberStampRisk,
		CooldownRecommended: summary.CooldownRecommended,
	}
}
