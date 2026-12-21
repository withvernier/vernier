package coord

import (
	"math"
	"slices"
	"strings"
	"time"
)

const (
	OversightShiftWindow       = 12 * time.Hour
	OversightMaxReviewDurSec   = 3600.0
	OversightFastApprovalSec   = 15.0
	OversightHighStreakMin     = 5
	OversightElevatedStreakMin = 3
	OversightHighVolumeMin     = 8
	OversightHighMedianSec     = 20.0
	OversightElevatedVolumeMin = 4
	OversightElevatedMedianSec = 25.0
	OversightCooldownWindow    = 60 * time.Minute
	OversightCooldownPause     = 5 * time.Minute
	OversightCooldownRunMin    = 12
)

// OversightDecision captures one raw operator decision used for oversight and Hedwig calculations.
type OversightDecision struct {
	CreatedAt time.Time
	DecidedAt time.Time
	Verdict   string
}

// OversightSummary aggregates deterministic review-fatigue and anti-rubber-stamp metrics.
type OversightSummary struct {
	DecisionsTotal      int
	ApprovedCount       int
	InterventionsCount  int
	CleanStreak         int
	FastApprovalsCount  int
	FastStreakMax       int
	InterventionRate    float64
	MedianReviewSec     float64
	RubberStampRisk     string
	CooldownRecommended bool
}

type classifiedOversightDecision struct {
	createdAt time.Time
	decidedAt time.Time
	approved  bool
}

// ComputeOperatorOversight deterministically computes shift review-fatigue and anti-rubber-stamp metrics.
func ComputeOperatorOversight(decisions []OversightDecision, windowEnd time.Time) OversightSummary {
	summary := OversightSummary{
		RubberStampRisk: HedwigRubberStampLow,
	}
	classified := normalizeOversightDecisions(decisions)
	if len(classified) == 0 {
		return summary
	}

	durations := make([]float64, 0, len(classified))
	curFast := 0
	maxFast := 0
	prevUnmeasuredApprove := false

	for i, d := range classified {
		summary.DecisionsTotal++
		durSec, hasDur := oversightDecisionReviewSeconds(classified, i)
		if hasDur && durSec >= 0 && durSec <= OversightMaxReviewDurSec {
			durations = append(durations, durSec)
		}
		if !d.approved {
			summary.InterventionsCount++
			summary.CleanStreak = 0
			curFast = 0
			prevUnmeasuredApprove = false
			continue
		}
		summary.ApprovedCount++
		summary.CleanStreak++
		if hasDur && durSec < OversightFastApprovalSec {
			summary.FastApprovalsCount++
		}
		curFast, maxFast, prevUnmeasuredApprove = advanceOversightFastStreak(
			curFast, maxFast, prevUnmeasuredApprove, durSec, hasDur,
		)
	}

	summary.FastStreakMax = maxFast
	if summary.DecisionsTotal > 0 {
		rate := float64(summary.InterventionsCount) / float64(summary.DecisionsTotal)
		summary.InterventionRate = math.Round(rate*10000) / 10000
	}
	hasDur := len(durations) > 0
	if hasDur {
		summary.MedianReviewSec = math.Round(oversightMedianFloat64(durations)*10) / 10
	}
	summary.RubberStampRisk = classifyOversightRubberStampRisk(summary, hasDur)
	summary.CooldownRecommended = summary.RubberStampRisk == HedwigRubberStampHigh ||
		hasOversightContinuousFatigue(classified, windowEnd.UTC())
	return summary
}

func normalizeOversightDecisions(decisions []OversightDecision) []classifiedOversightDecision {
	out := make([]classifiedOversightDecision, 0, len(decisions))
	for _, d := range decisions {
		if d.DecidedAt.IsZero() {
			continue
		}
		approved, ok := classifyOversightVerdict(d.Verdict)
		if !ok {
			continue
		}
		var created time.Time
		if !d.CreatedAt.IsZero() {
			created = d.CreatedAt.UTC()
		}
		out = append(out, classifiedOversightDecision{
			createdAt: created,
			decidedAt: d.DecidedAt.UTC(),
			approved:  approved,
		})
	}
	slices.SortFunc(out, compareOversightDecisions)
	return out
}

func classifyOversightVerdict(raw string) (approved bool, valid bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return false, false
	}
	if strings.HasPrefix(v, "approve") || strings.HasPrefix(v, "accept") || strings.HasPrefix(v, "merge") {
		return true, true
	}
	return false, true
}

func compareOversightDecisions(a, b classifiedOversightDecision) int {
	if cmp := a.decidedAt.Compare(b.decidedAt); cmp != 0 {
		return cmp
	}
	if !a.createdAt.IsZero() && !b.createdAt.IsZero() {
		if cmp := a.createdAt.Compare(b.createdAt); cmp != 0 {
			return cmp
		}
	}
	if a.approved == b.approved {
		return 0
	}
	if a.approved {
		return -1
	}
	return 1
}

func oversightDecisionReviewSeconds(sorted []classifiedOversightDecision, idx int) (float64, bool) {
	d := sorted[idx]
	if !d.createdAt.IsZero() && !d.decidedAt.Before(d.createdAt) {
		start := d.createdAt
		if idx > 0 {
			prev := sorted[idx-1].decidedAt
			if prev.After(start) && !d.decidedAt.Before(prev) {
				start = prev
			}
		}
		return d.decidedAt.Sub(start).Seconds(), true
	}
	if idx > 0 && !d.decidedAt.Before(sorted[idx-1].decidedAt) {
		return d.decidedAt.Sub(sorted[idx-1].decidedAt).Seconds(), true
	}
	return 0, false
}

func advanceOversightFastStreak(cur, best int, prevUnmeasured bool, durSec float64, hasDur bool) (int, int, bool) {
	if !hasDur {
		return 0, best, true
	}
	if durSec >= OversightFastApprovalSec {
		return 0, best, false
	}
	if cur == 0 && prevUnmeasured {
		cur = 2
	} else {
		cur++
	}
	if cur > best {
		best = cur
	}
	return cur, best, false
}

func oversightMedianFloat64(values []float64) float64 {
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

func classifyOversightRubberStampRisk(s OversightSummary, hasDuration bool) string {
	if s.FastStreakMax >= OversightHighStreakMin ||
		(s.DecisionsTotal >= OversightHighVolumeMin && s.InterventionsCount == 0 && hasDuration && s.MedianReviewSec < OversightHighMedianSec) {
		return HedwigRubberStampHigh
	}
	if s.FastStreakMax >= OversightElevatedStreakMin ||
		(s.DecisionsTotal >= OversightElevatedVolumeMin && hasDuration && s.MedianReviewSec < OversightElevatedMedianSec) {
		return HedwigRubberStampElevated
	}
	return HedwigRubberStampLow
}

func hasOversightContinuousFatigue(sorted []classifiedOversightDecision, windowEnd time.Time) bool {
	if len(sorted) < OversightCooldownRunMin {
		return false
	}
	if windowEnd.IsZero() {
		windowEnd = sorted[len(sorted)-1].decidedAt
	}
	cutoff := windowEnd.Add(-OversightCooldownWindow)
	run := 0
	var prev time.Time
	for _, d := range sorted {
		if d.decidedAt.Before(cutoff) || d.decidedAt.After(windowEnd) {
			continue
		}
		if run == 0 || d.decidedAt.Sub(prev) < OversightCooldownPause {
			run++
		} else {
			run = 1
		}
		prev = d.decidedAt
		if run >= OversightCooldownRunMin {
			return true
		}
	}
	return false
}
