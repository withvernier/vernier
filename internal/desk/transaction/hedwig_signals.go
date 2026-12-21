package transaction

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
)

const (
	hedwigShiftWindow       = 12 * time.Hour
	hedwigMaxReviewDurSec   = 3600.0
	hedwigFastApprovalSec   = 15.0
	hedwigHighStreakMin     = 5
	hedwigElevatedStreakMin = 3
	hedwigHighVolumeMin     = 8
	hedwigHighMedianSec     = 20.0
	hedwigElevatedVolumeMin = 4
	hedwigElevatedMedianSec = 25.0
	hedwigCooldownWindow    = 60 * time.Minute
	hedwigCooldownPause     = 5 * time.Minute
	hedwigCooldownRunMin    = 12
)

type hedwigDecisionSample struct {
	CreatedAt time.Time
	DecidedAt time.Time
	Approved  bool
}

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
		SinceTs: now.Add(-hedwigShiftWindow),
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
	sig := coord.HedwigSignals{
		CurrentLevel:    level,
		RubberStampRisk: coord.HedwigRubberStampLow,
	}
	classified := classifyHedwigDecisions(rows)
	if len(classified) == 0 {
		return sig
	}

	slices.SortFunc(classified, compareHedwigDecisions)

	durations := make([]float64, 0, len(classified))
	curFastStreak := 0
	maxFastStreak := 0
	prevUnknownApproval := false

	for i, d := range classified {
		sig.RecentDecisions++
		durSec, hasDur := hedwigDecisionReviewSeconds(classified, i)
		if hasDur && durSec >= 0 && durSec <= hedwigMaxReviewDurSec {
			durations = append(durations, durSec)
		}
		if !d.Approved {
			sig.RecentReturns++
			sig.CleanStreak = 0
			curFastStreak = 0
			prevUnknownApproval = false
			continue
		}
		sig.CleanStreak++
		curFastStreak, maxFastStreak, prevUnknownApproval = advanceHedwigFastStreak(
			curFastStreak, maxFastStreak, prevUnknownApproval, durSec, hasDur,
		)
	}

	if len(durations) > 0 {
		sig.MedianReviewSec = math.Round(hedwigMedianFloat64(durations)*10) / 10
	}
	sig.RubberStampRisk = classifyHedwigRubberStampRisk(
		sig.RecentDecisions, sig.RecentReturns, maxFastStreak, sig.MedianReviewSec, len(durations) > 0,
	)
	sig.CooldownRecommended = sig.RubberStampRisk == coord.HedwigRubberStampHigh ||
		hasHedwigContinuousFatigue(classified, windowEnd.UTC())
	return sig
}

func classifyHedwigDecisions(rows []dbgen.ActivityListOperatorDecisionsRow) []hedwigDecisionSample {
	out := make([]hedwigDecisionSample, 0, len(rows))
	for _, r := range rows {
		if r.DecidedAt.IsZero() {
			continue
		}
		approved, ok := classifyHedwigVerdict(r.Verdict)
		if !ok {
			continue
		}
		var created time.Time
		if !r.CreatedAt.IsZero() {
			created = r.CreatedAt.UTC()
		}
		out = append(out, hedwigDecisionSample{
			CreatedAt: created,
			DecidedAt: r.DecidedAt.UTC(),
			Approved:  approved,
		})
	}
	return out
}

func advanceHedwigFastStreak(cur, best int, prevUnknown bool, durSec float64, hasDur bool) (int, int, bool) {
	if !hasDur {
		return 0, best, true
	}
	if durSec >= hedwigFastApprovalSec {
		return 0, best, false
	}
	if cur == 0 && prevUnknown {
		cur = 2
	} else {
		cur++
	}
	if cur > best {
		best = cur
	}
	return cur, best, false
}

func classifyHedwigVerdict(raw string) (approved bool, valid bool) {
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

func compareHedwigDecisions(a, b hedwigDecisionSample) int {
	if !a.DecidedAt.Equal(b.DecidedAt) {
		if a.DecidedAt.Before(b.DecidedAt) {
			return -1
		}
		return 1
	}
	if !a.CreatedAt.IsZero() && !b.CreatedAt.IsZero() && !a.CreatedAt.Equal(b.CreatedAt) {
		if a.CreatedAt.Before(b.CreatedAt) {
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

func hedwigDecisionReviewSeconds(sorted []hedwigDecisionSample, idx int) (float64, bool) {
	d := sorted[idx]
	if !d.CreatedAt.IsZero() && !d.DecidedAt.Before(d.CreatedAt) {
		start := d.CreatedAt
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

func hedwigMedianFloat64(values []float64) float64 {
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

func classifyHedwigRubberStampRisk(decisionsTotal, returnsCount, fastStreakMax int, medianSec float64, hasDuration bool) string {
	if fastStreakMax >= hedwigHighStreakMin ||
		(decisionsTotal >= hedwigHighVolumeMin && returnsCount == 0 && hasDuration && medianSec < hedwigHighMedianSec) {
		return coord.HedwigRubberStampHigh
	}
	if fastStreakMax >= hedwigElevatedStreakMin ||
		(decisionsTotal >= hedwigElevatedVolumeMin && hasDuration && medianSec < hedwigElevatedMedianSec) {
		return coord.HedwigRubberStampElevated
	}
	return coord.HedwigRubberStampLow
}

func hasHedwigContinuousFatigue(sorted []hedwigDecisionSample, windowEnd time.Time) bool {
	if len(sorted) < hedwigCooldownRunMin {
		return false
	}
	if windowEnd.IsZero() {
		windowEnd = sorted[len(sorted)-1].DecidedAt
	}
	cutoff := windowEnd.Add(-hedwigCooldownWindow)
	run := 0
	var prev time.Time
	for _, d := range sorted {
		if d.DecidedAt.Before(cutoff) || d.DecidedAt.After(windowEnd) {
			continue
		}
		if run == 0 || d.DecidedAt.Sub(prev) < hedwigCooldownPause {
			run++
		} else {
			run = 1
		}
		prev = d.DecidedAt
		if run >= hedwigCooldownRunMin {
			return true
		}
	}
	return false
}
