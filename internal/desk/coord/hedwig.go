package coord

import (
	"fmt"
	"path"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/riskpath"
)

const (
	HedwigDirectionPromote = "promote"
	HedwigDirectionHold    = "hold"
	HedwigDirectionDemote  = "demote"

	HedwigRubberStampLow      = "low"
	HedwigRubberStampElevated = "elevated"
	HedwigRubberStampHigh     = "high"

	HedwigReasonCleanStreakReady   = "clean_streak_ready"
	HedwigReasonHighReturnRate     = "high_return_rate"
	HedwigReasonEvalOrGuard        = "eval_or_guard_incident"
	HedwigReasonSpecConflictSpike  = "spec_conflict_spike"
	HedwigReasonRubberStampBrake   = "rubber_stamp_brake"
	HedwigReasonBalanced           = "balanced"
	AntiRubberStampGuardReasonCode = "anti_rubber_stamp_guard"

	hedwigMinReturnDecisions = 4
	hedwigHighReturnRatePct  = 35
	hedwigSpecConflictSpike  = 2
	hedwigPromoteMinStreak   = 8
)

// HedwigSignals captures calibration and oversight telemetry for dynamic A0-A4 control tuning.
type HedwigSignals struct {
	CurrentLevel        string  `json:"current_level"`
	RecentDecisions     int     `json:"recent_decisions"`
	RecentReturns       int     `json:"recent_returns"`
	EvalFailures        int     `json:"eval_failures"`
	TestGuardFindings   int     `json:"test_guard_findings"`
	SpecTestConflicts   int     `json:"spec_test_conflicts"`
	CleanStreak         int     `json:"clean_streak"`
	RubberStampRisk     string  `json:"rubber_stamp_risk"`
	CooldownRecommended bool    `json:"cooldown_recommended"`
	MedianReviewSec     float64 `json:"median_review_sec"`
}

// HedwigCalibrationAdvice is the deterministic A0-A4 calibration recommendation for one cycle.
type HedwigCalibrationAdvice struct {
	CurrentLevel          string `json:"current_level"`
	SuggestedLevel        string `json:"suggested_level"`
	Direction             string `json:"direction"`
	ReasonCode            string `json:"reason_code"`
	Reason                string `json:"reason"`
	AntiRubberStampActive bool   `json:"anti_rubber_stamp_active"`
}

// AntiRubberStampCheck describes whether a high-risk decision requires deliberate operator confirmation.
type AntiRubberStampCheck struct {
	RequireDeliberateConfirm bool   `json:"require_deliberate_confirm"`
	BlockAutoDelegation      bool   `json:"block_auto_delegation"`
	PromptReason             string `json:"prompt_reason"`
}

var (
	hedwigCriticalPrefixes = []string{
		"openspec",
		"docs/adr",
		"internal/eval",
		"internal/security",
		".github/workflows",
	}
	hedwigCriticalSegments = []string{
		"sql/migrations",
		"db/migrations",
		"migrations",
		"auth",
		"security",
		"testguard",
	}
)

// EvaluateHedwigCalibration deterministically computes an A0-A4 calibration step bounded to +/-1 level.
func EvaluateHedwigCalibration(sig HedwigSignals) HedwigCalibrationAdvice {
	cur, ok := NormalizeControlLevel(sig.CurrentLevel)
	if !ok {
		cur = ControlLevelA0
	}
	rsRisk := normalizeRubberStampRisk(sig.RubberStampRisk)
	antiActive := rsRisk == HedwigRubberStampHigh || sig.CooldownRecommended

	if sig.EvalFailures > 0 || sig.TestGuardFindings > 0 {
		return buildDemoteAdvice(
			cur,
			antiActive,
			HedwigReasonEvalOrGuard,
			fmt.Sprintf("Зафиксированы инциденты Evaluator (%d) или test-guard (%d)", sig.EvalFailures, sig.TestGuardFindings),
		)
	}
	if sig.SpecTestConflicts >= hedwigSpecConflictSpike {
		return buildDemoteAdvice(
			cur,
			antiActive,
			HedwigReasonSpecConflictSpike,
			fmt.Sprintf("Всплеск конфликтов спецификаций и тестов (%d)", sig.SpecTestConflicts),
		)
	}
	if sig.RecentDecisions >= hedwigMinReturnDecisions && sig.RecentReturns > 0 &&
		sig.RecentReturns*100 >= sig.RecentDecisions*hedwigHighReturnRatePct {
		ratePct := float64(sig.RecentReturns) * 100 / float64(sig.RecentDecisions)
		return buildDemoteAdvice(
			cur,
			antiActive,
			HedwigReasonHighReturnRate,
			fmt.Sprintf("Высокая доля возвратов (%.0f%% из %d решений)", ratePct, sig.RecentDecisions),
		)
	}

	if antiActive {
		if ControlLevelRank(cur) >= ControlLevelRank(ControlLevelA3) {
			next := stepControlLevel(cur, -1)
			return HedwigCalibrationAdvice{
				CurrentLevel:          cur,
				SuggestedLevel:        next,
				Direction:             HedwigDirectionDemote,
				ReasonCode:            HedwigReasonRubberStampBrake,
				Reason:                fmt.Sprintf("Активен риск штамповки или требуется пауза: снижаем уровень до %s", strings.ToUpper(next)),
				AntiRubberStampActive: true,
			}
		}
		return HedwigCalibrationAdvice{
			CurrentLevel:          cur,
			SuggestedLevel:        cur,
			Direction:             HedwigDirectionHold,
			ReasonCode:            HedwigReasonRubberStampBrake,
			Reason:                fmt.Sprintf("Активен риск штамповки или требуется пауза: повышение заблокировано, сохраняем %s", strings.ToUpper(cur)),
			AntiRubberStampActive: true,
		}
	}

	if sig.CleanStreak >= hedwigPromoteMinStreak &&
		sig.RecentReturns == 0 &&
		sig.EvalFailures == 0 &&
		sig.TestGuardFindings == 0 &&
		sig.SpecTestConflicts == 0 &&
		rsRisk == HedwigRubberStampLow {
		next := stepControlLevel(cur, 1)
		if next == cur {
			return HedwigCalibrationAdvice{
				CurrentLevel:   cur,
				SuggestedLevel: cur,
				Direction:      HedwigDirectionHold,
				ReasonCode:     HedwigReasonCleanStreakReady,
				Reason:         fmt.Sprintf("Устойчивая чистая серия (%d подряд): достигнут максимальный уровень A4", sig.CleanStreak),
			}
		}
		return HedwigCalibrationAdvice{
			CurrentLevel:   cur,
			SuggestedLevel: next,
			Direction:      HedwigDirectionPromote,
			ReasonCode:     HedwigReasonCleanStreakReady,
			Reason:         fmt.Sprintf("Устойчивая чистая серия (%d подряд без возвратов и инцидентов): можно повысить уровень до %s", sig.CleanStreak, strings.ToUpper(next)),
		}
	}

	return HedwigCalibrationAdvice{
		CurrentLevel:   cur,
		SuggestedLevel: cur,
		Direction:      HedwigDirectionHold,
		ReasonCode:     HedwigReasonBalanced,
		Reason:         fmt.Sprintf("Текущие сигналы стабильны: сохраняем уровень контроля %s", strings.ToUpper(cur)),
	}
}

// EvaluateAntiRubberStamp checks whether active oversight fatigue requires deliberate operator confirmation.
func EvaluateAntiRubberStamp(sig HedwigSignals, risk string, gate string, touchedPaths []string) AntiRubberStampCheck {
	rsRisk := normalizeRubberStampRisk(sig.RubberStampRisk)
	if rsRisk != HedwigRubberStampHigh && !sig.CooldownRecommended {
		return AntiRubberStampCheck{}
	}

	var triggers []string
	if strings.EqualFold(strings.TrimSpace(risk), string(deskkit.RiskHigh)) {
		triggers = append(triggers, "risk=high")
	}
	if normGate, ok := deskkit.NormalizeGateStage(gate); ok && normGate == "A3" {
		triggers = append(triggers, "гейт A3")
	}
	criticalPaths := collectHedwigCriticalPaths(touchedPaths)
	if len(criticalPaths) > 0 {
		triggers = append(triggers, "критичные пути: "+strings.Join(criticalPaths, ", "))
	}
	if len(triggers) == 0 {
		return AntiRubberStampCheck{}
	}

	cause := "рекомендована пауза для оператора"
	switch {
	case rsRisk == HedwigRubberStampHigh && sig.CooldownRecommended:
		cause = "высокий риск штамповки и рекомендована пауза"
	case rsRisk == HedwigRubberStampHigh:
		cause = "высокий риск штамповки одобрений"
	}

	return AntiRubberStampCheck{
		RequireDeliberateConfirm: true,
		BlockAutoDelegation:      true,
		PromptReason:             fmt.Sprintf("Требуется осознанное подтверждение оператора (%s; %s)", cause, strings.Join(triggers, ", ")),
	}
}

func buildDemoteAdvice(cur string, antiActive bool, code, detail string) HedwigCalibrationAdvice {
	next := stepControlLevel(cur, -1)
	if next == cur {
		return HedwigCalibrationAdvice{
			CurrentLevel:          cur,
			SuggestedLevel:        cur,
			Direction:             HedwigDirectionHold,
			ReasonCode:            code,
			Reason:                fmt.Sprintf("%s: уровень контроля остаётся на минимуме %s", detail, strings.ToUpper(cur)),
			AntiRubberStampActive: antiActive,
		}
	}
	return HedwigCalibrationAdvice{
		CurrentLevel:          cur,
		SuggestedLevel:        next,
		Direction:             HedwigDirectionDemote,
		ReasonCode:            code,
		Reason:                fmt.Sprintf("%s: рекомендуется снизить уровень до %s", detail, strings.ToUpper(next)),
		AntiRubberStampActive: antiActive,
	}
}

func normalizeRubberStampRisk(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case HedwigRubberStampLow:
		return HedwigRubberStampLow
	case HedwigRubberStampElevated:
		return HedwigRubberStampElevated
	case HedwigRubberStampHigh:
		return HedwigRubberStampHigh
	default:
		return ""
	}
}

func stepControlLevel(level string, delta int) string {
	levels := [5]string{ControlLevelA0, ControlLevelA1, ControlLevelA2, ControlLevelA3, ControlLevelA4}
	rank := ControlLevelRank(level)
	if rank < 0 {
		rank = 0
	}
	switch {
	case delta > 0:
		rank++
	case delta < 0:
		rank--
	}
	if rank < 0 {
		rank = 0
	}
	if rank >= len(levels) {
		rank = len(levels) - 1
	}
	return levels[rank]
}

func collectHedwigCriticalPaths(paths []string) []string {
	var out []string
	for _, p := range riskpath.Normalize(paths) {
		if isHedwigCriticalPath(p) {
			out = append(out, p)
		}
	}
	return out
}

func isHedwigCriticalPath(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	clean := strings.ReplaceAll(trimmed, "\\", "/")
	clean = path.Clean(clean)
	clean = strings.TrimPrefix(clean, "./")
	clean = strings.TrimPrefix(clean, "/")
	lower := strings.ToLower(clean)
	if lower == "" || lower == "." {
		return false
	}
	for _, pfx := range hedwigCriticalPrefixes {
		if lower == pfx || strings.HasPrefix(lower, pfx+"/") {
			return true
		}
	}
	for _, seg := range hedwigCriticalSegments {
		if lower == seg ||
			strings.HasPrefix(lower, seg+"/") ||
			strings.HasSuffix(lower, "/"+seg) ||
			strings.Contains(lower, "/"+seg+"/") {
			return true
		}
	}
	return false
}
