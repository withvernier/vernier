package coordination

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

const (
	hedwigLiveShiftWindow        = 12 * time.Hour
	hedwigLiveMaxReviewSec       = 3600.0
	hedwigLiveFastApprovalSec    = 15.0
	hedwigLiveHighStreakMin      = 5
	hedwigLiveElevatedStreakMin  = 3
	hedwigLiveHighVolumeMin      = 8
	hedwigLiveHighMedianSec      = 20.0
	hedwigLiveElevatedVolumeMin  = 4
	hedwigLiveElevatedMedianSec  = 25.0
	hedwigLiveCooldownWindow     = 60 * time.Minute
	hedwigLiveCooldownGap        = 5 * time.Minute
	hedwigLiveCooldownMinRun     = 12
	hedwigLiveOverrideDegradeMin = 4
	hedwigLiveOverrideDegradePct = 0.35

	HedwigReasonCodeRubberStampHigh     = "rubber_stamp_high"
	HedwigReasonCodeCooldownRecommended = "cooldown_recommended"
	HedwigReasonCodeHighOverrideRate    = "high_override_rate"
)

// HedwigLiveSummary captures compact live Hedwig calibration and oversight telemetry.
type HedwigLiveSummary struct {
	DecisionCount       int      `json:"decision_count"`
	ReturnCount         int      `json:"return_count"`
	AgreementRate       float64  `json:"agreement_rate"`
	FalsePositiveRate   float64  `json:"false_positive_rate"`
	RubberStampRate     float64  `json:"rubber_stamp_rate"`
	RubberStampRisk     string   `json:"rubber_stamp_risk"`
	MedianReviewSec     float64  `json:"median_review_sec"`
	CooldownRecommended bool     `json:"cooldown_recommended"`
	SuggestedLevel      string   `json:"suggested_level,omitempty"`
	Direction           string   `json:"direction,omitempty"`
	Degraded            bool     `json:"degraded"`
	Reasons             []string `json:"reasons,omitempty"`
}

type hedwigShiftEvent struct {
	createdAt time.Time
	decidedAt time.Time
	approved  bool
}

// loadHedwigLiveSummary queries shift operator decisions on a best-effort basis and computes live Hedwig telemetry.
func loadHedwigLiveSummary(
	ctx context.Context,
	q *dbgen.Queries,
	currentLevel string,
	cal AutonomyCalibrationStats,
	now time.Time,
) HedwigLiveSummary {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if q == nil {
		return ComputeHedwigLiveSummary(currentLevel, nil, cal, now)
	}
	rows, err := q.ActivityListOperatorDecisions(ctx, dbgen.ActivityListOperatorDecisionsParams{
		SinceTs: now.Add(-hedwigLiveShiftWindow),
		UntilTs: now,
	})
	if err != nil {
		return ComputeHedwigLiveSummary(currentLevel, nil, cal, now)
	}
	return ComputeHedwigLiveSummary(currentLevel, rows, cal, now)
}

// ComputeHedwigLiveSummary computes live Hedwig calibration telemetry from shift decisions and delegation stats.
func ComputeHedwigLiveSummary(
	currentLevel string,
	rows []dbgen.ActivityListOperatorDecisionsRow,
	cal AutonomyCalibrationStats,
	now time.Time,
) HedwigLiveSummary {
	level, ok := NormalizeControlLevel(currentLevel)
	if !ok {
		level = ControlLevelA0
	}
	events := normalizeHedwigShiftEvents(rows)
	if len(events) == 0 {
		advice := coord.EvaluateHedwigCalibration(coord.HedwigSignals{
			CurrentLevel:    level,
			RubberStampRisk: coord.HedwigRubberStampLow,
		})
		return HedwigLiveSummary{
			RubberStampRisk: coord.HedwigRubberStampLow,
			SuggestedLevel:  advice.SuggestedLevel,
			Direction:       advice.Direction,
		}
	}

	metrics := aggregateHedwigShiftMetrics(events, now.UTC())
	sig := coord.HedwigSignals{
		CurrentLevel:        level,
		RecentDecisions:     metrics.total,
		RecentReturns:       metrics.returns,
		CleanStreak:         metrics.cleanStreak,
		RubberStampRisk:     metrics.rubberStampRisk,
		CooldownRecommended: metrics.cooldown,
		MedianReviewSec:     metrics.medianSec,
	}
	advice := coord.EvaluateHedwigCalibration(sig)

	approvedCount := metrics.total - metrics.returns
	agreementRate := roundRate4(float64(approvedCount) / float64(metrics.total))
	falsePositiveRate := roundRate4(float64(metrics.returns) / float64(metrics.total))
	if cal.DelegatedCount > 0 {
		falsePositiveRate = roundRate4(cal.OverrideRate)
	}
	rubberStampRate := roundRate4(float64(metrics.fastApprovals) / float64(metrics.total))

	reasons := collectHedwigDegradationReasons(sig, advice, cal)
	return HedwigLiveSummary{
		DecisionCount:       metrics.total,
		ReturnCount:         metrics.returns,
		AgreementRate:       agreementRate,
		FalsePositiveRate:   falsePositiveRate,
		RubberStampRate:     rubberStampRate,
		RubberStampRisk:     metrics.rubberStampRisk,
		MedianReviewSec:     metrics.medianSec,
		CooldownRecommended: metrics.cooldown,
		SuggestedLevel:      advice.SuggestedLevel,
		Direction:           advice.Direction,
		Degraded:            len(reasons) > 0,
		Reasons:             reasons,
	}
}

type hedwigShiftMetrics struct {
	total           int
	returns         int
	cleanStreak     int
	fastApprovals   int
	medianSec       float64
	rubberStampRisk string
	cooldown        bool
}

func normalizeHedwigShiftEvents(rows []dbgen.ActivityListOperatorDecisionsRow) []hedwigShiftEvent {
	out := make([]hedwigShiftEvent, 0, len(rows))
	for _, r := range rows {
		if r.DecidedAt.IsZero() {
			continue
		}
		approved, valid := parseHedwigShiftVerdict(r.Verdict)
		if !valid {
			continue
		}
		ev := hedwigShiftEvent{
			decidedAt: r.DecidedAt.UTC(),
			approved:  approved,
		}
		if !r.CreatedAt.IsZero() {
			ev.createdAt = r.CreatedAt.UTC()
		}
		out = append(out, ev)
	}
	slices.SortFunc(out, func(a, b hedwigShiftEvent) int {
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
	})
	return out
}

func parseHedwigShiftVerdict(raw string) (approved bool, valid bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return false, false
	}
	if strings.HasPrefix(v, "approve") || strings.HasPrefix(v, "accept") || strings.HasPrefix(v, "merge") {
		return true, true
	}
	return false, true
}

func aggregateHedwigShiftMetrics(events []hedwigShiftEvent, windowEnd time.Time) hedwigShiftMetrics {
	durations := make([]float64, 0, len(events))
	var m hedwigShiftMetrics
	curFast, maxFast := 0, 0
	prevUnmeasuredApprove := false

	for i, ev := range events {
		m.total++
		dur, ok := shiftReviewDurationSec(events, i)
		if ok && dur >= 0 && dur <= hedwigLiveMaxReviewSec {
			durations = append(durations, dur)
		}
		if !ev.approved {
			m.returns++
			m.cleanStreak = 0
			curFast = 0
			prevUnmeasuredApprove = false
			continue
		}
		m.cleanStreak++
		if !ok {
			curFast = 0
			prevUnmeasuredApprove = true
			continue
		}
		if dur < hedwigLiveFastApprovalSec {
			m.fastApprovals++
			if curFast == 0 && prevUnmeasuredApprove {
				curFast = 2
			} else {
				curFast++
			}
			if curFast > maxFast {
				maxFast = curFast
			}
		} else {
			curFast = 0
		}
		prevUnmeasuredApprove = false
	}

	hasDur := len(durations) > 0
	if hasDur {
		slices.Sort(durations)
		mid := len(durations) / 2
		med := durations[mid]
		if len(durations)%2 == 0 {
			med = (durations[mid-1] + durations[mid]) / 2
		}
		m.medianSec = math.Round(med*10) / 10
	}
	m.rubberStampRisk = scoreShiftRubberStampRisk(m.total, m.returns, maxFast, m.medianSec, hasDur)
	m.cooldown = m.rubberStampRisk == coord.HedwigRubberStampHigh || hasShiftFatigueRun(events, windowEnd)
	return m
}

func shiftReviewDurationSec(events []hedwigShiftEvent, idx int) (float64, bool) {
	ev := events[idx]
	if !ev.createdAt.IsZero() && !ev.decidedAt.Before(ev.createdAt) {
		start := ev.createdAt
		if idx > 0 {
			prev := events[idx-1].decidedAt
			if prev.After(start) && !ev.decidedAt.Before(prev) {
				start = prev
			}
		}
		return ev.decidedAt.Sub(start).Seconds(), true
	}
	if idx > 0 && !ev.decidedAt.Before(events[idx-1].decidedAt) {
		return ev.decidedAt.Sub(events[idx-1].decidedAt).Seconds(), true
	}
	return 0, false
}

func scoreShiftRubberStampRisk(total, returns, maxFast int, medianSec float64, hasDur bool) string {
	if maxFast >= hedwigLiveHighStreakMin ||
		(total >= hedwigLiveHighVolumeMin && returns == 0 && hasDur && medianSec < hedwigLiveHighMedianSec) {
		return coord.HedwigRubberStampHigh
	}
	if maxFast >= hedwigLiveElevatedStreakMin ||
		(total >= hedwigLiveElevatedVolumeMin && hasDur && medianSec < hedwigLiveElevatedMedianSec) {
		return coord.HedwigRubberStampElevated
	}
	return coord.HedwigRubberStampLow
}

func hasShiftFatigueRun(events []hedwigShiftEvent, windowEnd time.Time) bool {
	if len(events) < hedwigLiveCooldownMinRun {
		return false
	}
	if windowEnd.IsZero() {
		windowEnd = events[len(events)-1].decidedAt
	}
	cutoff := windowEnd.Add(-hedwigLiveCooldownWindow)
	run := 0
	var prev time.Time
	for _, ev := range events {
		if ev.decidedAt.Before(cutoff) || ev.decidedAt.After(windowEnd) {
			continue
		}
		if run == 0 || ev.decidedAt.Sub(prev) < hedwigLiveCooldownGap {
			run++
		} else {
			run = 1
		}
		prev = ev.decidedAt
		if run >= hedwigLiveCooldownMinRun {
			return true
		}
	}
	return false
}

func collectHedwigDegradationReasons(
	sig coord.HedwigSignals,
	advice coord.HedwigCalibrationAdvice,
	cal AutonomyCalibrationStats,
) []string {
	var reasons []string
	add := func(code string) {
		if code != "" && !slices.Contains(reasons, code) {
			reasons = append(reasons, code)
		}
	}
	if sig.RubberStampRisk == coord.HedwigRubberStampHigh {
		add(HedwigReasonCodeRubberStampHigh)
	}
	if sig.CooldownRecommended {
		add(HedwigReasonCodeCooldownRecommended)
	}
	if advice.Direction == coord.HedwigDirectionDemote && advice.ReasonCode != coord.HedwigReasonRubberStampBrake {
		add(advice.ReasonCode)
	}
	if cal.DelegatedCount >= hedwigLiveOverrideDegradeMin && cal.OverrideRate >= hedwigLiveOverrideDegradePct {
		add(HedwigReasonCodeHighOverrideRate)
	}
	return reasons
}

func roundRate4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return math.Round(v*10000) / 10000
}

func autonomySettingsFromRow(s dbgen.AutonomyGetSettingsRow) AutonomySettings {
	ctrlLevel, ok := NormalizeControlLevel(s.ControlLevel)
	if !ok {
		ctrlLevel, _ = NormalizeControlLevel(s.AutonomyMode)
	}
	if ctrlLevel == "" {
		ctrlLevel = ControlLevelA0
	}
	autoStage, maxRisk, _ := coord.ControlLevelToAxes(ctrlLevel)
	if norm, valid := coord.NormalizeAutoStage(s.AutoStage); valid {
		autoStage = norm
	}
	if norm, valid := coord.NormalizeAutoRisk(s.MaxAutoRisk); valid {
		maxRisk = norm
	}
	targetMode := coord.MergeTargetMain
	if norm, valid := coord.NormalizeMergeTargetMode(s.MergeTargetMode); valid {
		targetMode = norm
	}
	hedwigPolicy := coord.HedwigPolicyPause
	if norm, valid := coord.NormalizeHedwigPolicy(s.HedwigPolicy); valid {
		hedwigPolicy = norm
	}
	return AutonomySettings{
		ControlLevel:     ctrlLevel,
		AutonomyMode:     ControlLevelToLegacyMode(ctrlLevel),
		AutoStage:        autoStage,
		MaxAutoRisk:      maxRisk,
		MergeTargetMode:  targetMode,
		HedwigPolicy:     hedwigPolicy,
		LeaseUntil:       s.LeaseUntil,
		AuditSamplePct:   int(s.AuditSamplePct),
		MergeVetoSeconds: int(s.MergeVetoSeconds),
		UpdatedAt:        s.UpdatedAt,
	}
}

func resolveAutonomyAxesUpdate(cur AutonomySettings, req CoordinatorAutonomyUpdateRequest) (ctrlLevel, autoStage, maxRisk string, err error) {
	ctrlLevel, autoStage, maxRisk = cur.ControlLevel, cur.AutoStage, cur.MaxAutoRisk
	if req.ControlLevel != nil {
		next, valid := NormalizeControlLevel(*req.ControlLevel)
		if !valid {
			return "", "", "", deskkit.Problem("Недопустимый control_level (разрешены: a0, a1, a2, a3, a4)")
		}
		ctrlLevel = next
		autoStage, maxRisk, _ = coord.ControlLevelToAxes(ctrlLevel)
	} else if req.AutonomyMode != nil {
		next, valid := NormalizeControlLevel(*req.AutonomyMode)
		if !valid {
			return "", "", "", deskkit.Problem("Недопустимый autonomy_mode (strict/a0, a1, semi_auto/a2, a3, green_autopilot/a4)")
		}
		ctrlLevel = next
		autoStage, maxRisk, _ = coord.ControlLevelToAxes(ctrlLevel)
	}
	if req.AutoStage != nil {
		next, valid := coord.NormalizeAutoStage(*req.AutoStage)
		if !valid {
			return "", "", "", deskkit.Problem("Недопустимый auto_stage (разрешены: manual, triage, review, merge)")
		}
		autoStage = next
	}
	if req.MaxAutoRisk != nil {
		next, valid := coord.NormalizeAutoRisk(*req.MaxAutoRisk)
		if !valid {
			return "", "", "", deskkit.Problem("Недопустимый max_auto_risk (разрешены: low, standard, elevated, all)")
		}
		maxRisk = next
	}
	if req.AutoStage != nil || req.MaxAutoRisk != nil {
		ctrlLevel = coord.AxesToControlLevel(autoStage, maxRisk)
	}
	return ctrlLevel, autoStage, maxRisk, nil
}

func resolveAutonomyUpdateParams(cur dbgen.AutonomyGetSettingsRow, req CoordinatorAutonomyUpdateRequest) (dbgen.AutonomyUpdateSettingsParams, error) {
	base := autonomySettingsFromRow(cur)
	ctrlLevel, autoStage, maxRisk, err := resolveAutonomyAxesUpdate(base, req)
	if err != nil {
		return dbgen.AutonomyUpdateSettingsParams{}, err
	}
	targetMode, hedwigPolicy := base.MergeTargetMode, base.HedwigPolicy
	leaseUntil := base.LeaseUntil
	samplePct, vetoSec := base.AuditSamplePct, base.MergeVetoSeconds
	if req.MergeTargetMode != nil {
		next, valid := coord.NormalizeMergeTargetMode(*req.MergeTargetMode)
		if !valid {
			return dbgen.AutonomyUpdateSettingsParams{}, deskkit.Problem("Недопустимый merge_target_mode (разрешены: main, shift_branch)")
		}
		targetMode = next
	}
	if req.HedwigPolicy != nil {
		next, valid := coord.NormalizeHedwigPolicy(*req.HedwigPolicy)
		if !valid {
			return dbgen.AutonomyUpdateSettingsParams{}, deskkit.Problem("Недопустимый hedwig_policy (разрешены: off, warn, pause)")
		}
		hedwigPolicy = next
	}
	if req.ClearLease {
		leaseUntil = nil
	} else if req.LeaseUntil != nil {
		if req.LeaseUntil.IsZero() {
			leaseUntil = nil
		} else {
			t := req.LeaseUntil.UTC()
			leaseUntil = &t
		}
	}
	if req.AuditSamplePct != nil {
		if samplePct = *req.AuditSamplePct; samplePct < 0 || samplePct > AutonomyAuditSampleMax {
			return dbgen.AutonomyUpdateSettingsParams{}, deskkit.Problem("audit_sample_pct должен быть от 0 до 50")
		}
	}
	if req.MergeVetoSeconds != nil {
		if vetoSec = *req.MergeVetoSeconds; vetoSec < 0 || vetoSec > AutonomyVetoSecondsMax {
			return dbgen.AutonomyUpdateSettingsParams{}, deskkit.Problem("merge_veto_seconds должен быть от 0 до 60")
		}
	}
	return dbgen.AutonomyUpdateSettingsParams{
		ControlLevel:     ctrlLevel,
		AutonomyMode:     ControlLevelToLegacyMode(ctrlLevel),
		AuditSamplePct:   int32(samplePct),
		MergeVetoSeconds: int32(vetoSec),
		AutoStage:        autoStage,
		MaxAutoRisk:      maxRisk,
		MergeTargetMode:  targetMode,
		HedwigPolicy:     hedwigPolicy,
		LeaseUntil:       leaseUntil,
	}, nil
}
