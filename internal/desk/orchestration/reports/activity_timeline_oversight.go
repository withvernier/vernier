package reports

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
)

const (
	oversightMaxReviewDurSec   = 3600.0
	oversightFastApprovalSec   = 15.0
	oversightHighStreakMin     = 5
	oversightElevatedStreakMin = 3
	oversightHighVolumeMin     = 8
	oversightHighMedianSec     = 20.0
	oversightElevatedVolumeMin = 4
	oversightElevatedMedianSec = 25.0
	oversightCooldownWindow    = 60 * time.Minute
	oversightCooldownPause     = 5 * time.Minute
	oversightCooldownRunMin    = 12

	RubberStampRiskLow      = "low"
	RubberStampRiskElevated = "elevated"
	RubberStampRiskHigh     = "high"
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

type classifiedDecision struct {
	CreatedAt    *time.Time
	DecidedAt    time.Time
	Approved     bool
	Intervention bool
}

// ComputeActivityOversight deterministically computes shift review-fatigue and rubber-stamp metrics.
func ComputeActivityOversight(samples []OperatorDecisionSample, windowEnd time.Time) ActivityTimelineOversight {
	result := ActivityTimelineOversight{
		RubberStampRisk: RubberStampRiskLow,
	}
	classified := make([]classifiedDecision, 0, len(samples))
	for _, s := range samples {
		if s.DecidedAt.IsZero() {
			continue
		}
		approved, ok := classifyOversightVerdict(s.Verdict)
		if !ok {
			continue
		}
		classified = append(classified, classifiedDecision{
			CreatedAt:    s.CreatedAt,
			DecidedAt:    s.DecidedAt.UTC(),
			Approved:     approved,
			Intervention: !approved,
		})
	}
	if len(classified) == 0 {
		return result
	}

	slices.SortFunc(classified, compareClassifiedDecisions)

	durations := make([]float64, 0, len(classified))
	curStreak := 0
	maxStreak := 0
	prevUnknownApproval := false

	for i, d := range classified {
		result.DecisionsTotal++
		if d.Approved {
			result.ApprovedCount++
		} else {
			result.InterventionsCount++
		}

		durSec, hasDur := decisionReviewSeconds(classified, i)
		if hasDur && durSec >= 0 && durSec <= oversightMaxReviewDurSec {
			durations = append(durations, durSec)
		}

		if d.Intervention {
			curStreak = 0
			prevUnknownApproval = false
			continue
		}
		if hasDur && durSec < oversightFastApprovalSec {
			if curStreak == 0 && prevUnknownApproval {
				curStreak = 2
			} else {
				curStreak++
			}
			prevUnknownApproval = false
			if curStreak > maxStreak {
				maxStreak = curStreak
			}
		} else if !hasDur {
			curStreak = 0
			prevUnknownApproval = true
		} else {
			curStreak = 0
			prevUnknownApproval = false
		}
	}

	result.FastStreakMax = maxStreak
	if result.DecisionsTotal > 0 {
		rate := float64(result.InterventionsCount) / float64(result.DecisionsTotal)
		result.InterventionRate = math.Round(rate*10000) / 10000
	}
	if len(durations) > 0 {
		result.MedianReviewSec = math.Round(medianFloat64(durations)*10) / 10
	}

	result.RubberStampRisk = classifyRubberStampRisk(result, len(durations) > 0)
	result.CooldownRecommended = result.RubberStampRisk == RubberStampRiskHigh ||
		hasContinuousSessionFatigue(classified, windowEnd.UTC())

	return result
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

func classifyOversightVerdict(raw string) (approved bool, valid bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return false, false
	}
	switch v {
	case "approve", "approved", "accept", "accepted", "merge", "merged":
		return true, true
	case "return", "returned", "changes_requested", "reject", "rejected", "edit", "edited", "override", "overridden", "veto", "vetoed":
		return false, true
	}
	if strings.HasPrefix(v, "approve") || strings.HasPrefix(v, "accept") || strings.HasPrefix(v, "merge") {
		return true, true
	}
	return false, true
}

func compareClassifiedDecisions(a, b classifiedDecision) int {
	if !a.DecidedAt.Equal(b.DecidedAt) {
		if a.DecidedAt.Before(b.DecidedAt) {
			return -1
		}
		return 1
	}
	if a.CreatedAt != nil && b.CreatedAt != nil && !a.CreatedAt.Equal(*b.CreatedAt) {
		if a.CreatedAt.Before(*b.CreatedAt) {
			return -1
		}
		return 1
	}
	if a.Approved != b.Approved {
		if a.Approved {
			return -1
		}
		return 1
	}
	return 0
}

func decisionReviewSeconds(sorted []classifiedDecision, idx int) (float64, bool) {
	d := sorted[idx]
	if d.CreatedAt != nil && !d.CreatedAt.IsZero() && !d.DecidedAt.Before(*d.CreatedAt) {
		start := d.CreatedAt.UTC()
		if idx > 0 {
			prevDecided := sorted[idx-1].DecidedAt
			if prevDecided.After(start) && !d.DecidedAt.Before(prevDecided) {
				start = prevDecided
			}
		}
		return d.DecidedAt.Sub(start).Seconds(), true
	}
	if idx > 0 && !d.DecidedAt.Before(sorted[idx-1].DecidedAt) {
		return d.DecidedAt.Sub(sorted[idx-1].DecidedAt).Seconds(), true
	}
	return 0, false
}

func medianFloat64(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func classifyRubberStampRisk(o ActivityTimelineOversight, hasDuration bool) string {
	if o.FastStreakMax >= oversightHighStreakMin ||
		(o.DecisionsTotal >= oversightHighVolumeMin && o.InterventionRate == 0 && hasDuration && o.MedianReviewSec < oversightHighMedianSec) {
		return RubberStampRiskHigh
	}
	if o.FastStreakMax >= oversightElevatedStreakMin ||
		(o.DecisionsTotal >= oversightElevatedVolumeMin && hasDuration && o.MedianReviewSec < oversightElevatedMedianSec) {
		return RubberStampRiskElevated
	}
	return RubberStampRiskLow
}

func hasContinuousSessionFatigue(sorted []classifiedDecision, windowEnd time.Time) bool {
	if len(sorted) < oversightCooldownRunMin {
		return false
	}
	if windowEnd.IsZero() {
		windowEnd = sorted[len(sorted)-1].DecidedAt
	}
	cutoff := windowEnd.Add(-oversightCooldownWindow)
	run := 0
	var prev time.Time
	for _, d := range sorted {
		if d.DecidedAt.Before(cutoff) || d.DecidedAt.After(windowEnd) {
			continue
		}
		if run == 0 || d.DecidedAt.Sub(prev) < oversightCooldownPause {
			run++
		} else {
			run = 1
		}
		prev = d.DecidedAt
		if run >= oversightCooldownRunMin {
			return true
		}
	}
	return false
}
