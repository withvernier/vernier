package reports

import (
	"context"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
)

const (
	RubberStampRiskLow      = coord.HedwigRubberStampLow
	RubberStampRiskElevated = coord.HedwigRubberStampElevated
	RubberStampRiskHigh     = coord.HedwigRubberStampHigh
)

// ActivityTimelineOversight aggregates review-fatigue and rubber-stamp telemetry for a shift window.
type ActivityTimelineOversight struct {
	DecisionsTotal      int     `json:"decisions_total"`
	ApprovedCount       int     `json:"approved_count"`
	InterventionsCount  int     `json:"interventions_count"`
	InterventionRate    float64 `json:"intervention_rate"`
	MedianReviewSec     float64 `json:"median_review_sec"`
	FastStreakMax       int     `json:"fast_streak_max"`
	RubberStampRisk     string  `json:"rubber_stamp_risk"`
	CooldownRecommended bool    `json:"cooldown_recommended"`
}

// OperatorDecisionSample captures one operator decision used for oversight computation.
type OperatorDecisionSample struct {
	CreatedAt *time.Time
	DecidedAt time.Time
	Verdict   string
}

// ComputeActivityOversight deterministically computes shift review-fatigue and rubber-stamp metrics.
func ComputeActivityOversight(samples []OperatorDecisionSample, windowEnd time.Time) ActivityTimelineOversight {
	decisions := make([]coord.OversightDecision, 0, len(samples))
	for _, s := range samples {
		var created time.Time
		if s.CreatedAt != nil && !s.CreatedAt.IsZero() {
			created = *s.CreatedAt
		}
		decisions = append(decisions, coord.OversightDecision{
			CreatedAt: created,
			DecidedAt: s.DecidedAt,
			Verdict:   s.Verdict,
		})
	}
	summary := coord.ComputeOperatorOversight(decisions, windowEnd)
	return ActivityTimelineOversight{
		DecisionsTotal:      summary.DecisionsTotal,
		ApprovedCount:       summary.ApprovedCount,
		InterventionsCount:  summary.InterventionsCount,
		InterventionRate:    summary.InterventionRate,
		MedianReviewSec:     summary.MedianReviewSec,
		FastStreakMax:       summary.FastStreakMax,
		RubberStampRisk:     summary.RubberStampRisk,
		CooldownRecommended: summary.CooldownRecommended,
	}
}

func collectActivityOversight(ctx context.Context, q *dbgen.Queries, from, to time.Time) (ActivityTimelineOversight, error) {
	rows, err := q.ActivityListOperatorDecisions(ctx, dbgen.ActivityListOperatorDecisionsParams{
		SinceTs: from,
		UntilTs: to,
	})
	if err != nil {
		return ActivityTimelineOversight{}, err
	}
	samples := make([]OperatorDecisionSample, 0, len(rows))
	for _, r := range rows {
		var createdPtr *time.Time
		if !r.CreatedAt.IsZero() {
			ts := r.CreatedAt
			createdPtr = &ts
		}
		samples = append(samples, OperatorDecisionSample{
			CreatedAt: createdPtr,
			DecidedAt: r.DecidedAt,
			Verdict:   r.Verdict,
		})
	}
	return ComputeActivityOversight(samples, to), nil
}
