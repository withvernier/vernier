package coordination

import (
	"context"
	"math"
	"slices"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/transaction"
)

const (
	hedwigLiveOverrideDegradeMin = 4
	hedwigLiveOverrideDegradePct = 0.35

	HedwigReasonCodeHighOverrideRate = "high_override_rate"
)

// HedwigLiveSummary captures compact live Hedwig agent and code reliability telemetry.
type HedwigLiveSummary struct {
	DecisionCount     int      `json:"decision_count"`
	RecentReturns     int      `json:"recent_returns"`
	EvalFailures      int      `json:"eval_failures"`
	TestGuardFindings int      `json:"test_guard_findings"`
	SpecTestConflicts int      `json:"spec_test_conflicts"`
	CleanStreak       int      `json:"clean_streak"`
	AgreementRate     float64  `json:"agreement_rate"`
	FalsePositiveRate float64  `json:"false_positive_rate"`
	SuggestedLevel    string   `json:"suggested_level,omitempty"`
	Direction         string   `json:"direction,omitempty"`
	Recommendation    string   `json:"recommendation,omitempty"`
	Degraded          bool     `json:"degraded"`
	Reasons           []string `json:"reasons,omitempty"`
}

// loadHedwigLiveSummary queries objective shift agent telemetry on a best-effort basis.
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
	sig := transaction.LoadLiveHedwigSignals(ctx, q, currentLevel, now)
	return ComputeHedwigLiveSummary(currentLevel, sig, cal)
}

// ComputeHedwigLiveSummary computes live Hedwig calibration telemetry from objective agent signals and delegation stats.
func ComputeHedwigLiveSummary(
	currentLevel string,
	sig coord.HedwigSignals,
	cal AutonomyCalibrationStats,
) HedwigLiveSummary {
	level, ok := NormalizeControlLevel(currentLevel)
	if !ok {
		level = ControlLevelA0
	}
	sig.CurrentLevel = level
	hasActivity := sig.RecentDecisions > 0 ||
		sig.RecentReturns > 0 ||
		sig.EvalFailures > 0 ||
		sig.TestGuardFindings > 0 ||
		sig.SpecTestConflicts > 0 ||
		sig.CleanStreak > 0
	if !hasActivity {
		advice := coord.EvaluateHedwigCalibration(coord.HedwigSignals{CurrentLevel: level})
		return HedwigLiveSummary{
			SuggestedLevel: advice.SuggestedLevel,
			Direction:      advice.Direction,
			Recommendation: advice.Reason,
		}
	}

	advice := coord.EvaluateHedwigCalibration(sig)
	guard := coord.EvaluateAgentReliabilityGuard(sig, "high")

	var agreementRate, falsePositiveRate float64
	if sig.RecentDecisions > 0 {
		approved := max(0, sig.RecentDecisions-sig.RecentReturns)
		agreementRate = roundRate4(float64(approved) / float64(sig.RecentDecisions))
		falsePositiveRate = roundRate4(float64(sig.RecentReturns) / float64(sig.RecentDecisions))
	}
	if cal.DelegatedCount > 0 {
		falsePositiveRate = roundRate4(cal.OverrideRate)
	}

	reasons := collectHedwigDegradationReasons(advice, guard, cal)
	return HedwigLiveSummary{
		DecisionCount:     sig.RecentDecisions,
		RecentReturns:     sig.RecentReturns,
		EvalFailures:      sig.EvalFailures,
		TestGuardFindings: sig.TestGuardFindings,
		SpecTestConflicts: sig.SpecTestConflicts,
		CleanStreak:       sig.CleanStreak,
		AgreementRate:     agreementRate,
		FalsePositiveRate: falsePositiveRate,
		SuggestedLevel:    advice.SuggestedLevel,
		Direction:         advice.Direction,
		Recommendation:    advice.Reason,
		Degraded:          len(reasons) > 0,
		Reasons:           reasons,
	}
}

func collectHedwigDegradationReasons(
	advice coord.HedwigCalibrationAdvice,
	guard coord.AgentReliabilityCheck,
	cal AutonomyCalibrationStats,
) []string {
	var reasons []string
	add := func(code string) {
		if code != "" && !slices.Contains(reasons, code) {
			reasons = append(reasons, code)
		}
	}
	for _, r := range guard.Reasons {
		add(r)
	}
	if advice.Direction == coord.HedwigDirectionDemote {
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
