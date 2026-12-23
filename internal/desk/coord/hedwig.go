package coord

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/riskpath"
)

// RankHedwigProfiles orders eligible profile IDs for a workload. Profiles
// with supported first-pass yield come first, ordered by yield. Ties and
// profiles without support retain the caller's default order. This is profile
// advice for a dispatch that has already satisfied the live policy.
func RankHedwigProfiles(workload ReliabilityWorkload, cohorts []ReliabilityCohort, defaults []string) []string {
	workload = workload.normalized()
	scores := make(map[string]float64)
	for _, c := range cohorts {
		if c.RunnerProfile != "" && c.Workload == workload && c.FirstPassYield.RecentEquivalent >= HedwigMinRecentDecidedParts {
			scores[c.RunnerProfile] = c.FirstPassYield.Value
		}
	}
	ranked := slices.Clone(defaults)
	slices.SortStableFunc(ranked, func(a, b string) int {
		aScore, aSupported := scores[a]
		bScore, bSupported := scores[b]
		switch {
		case aSupported && !bSupported:
			return -1
		case bSupported && !aSupported:
			return 1
		default:
			return cmp.Compare(bScore, aScore)
		}
	})
	return ranked
}

const (
	HedwigDirectionPromote = "promote"
	HedwigDirectionHold    = "hold"
	HedwigDirectionDemote  = "demote"

	HedwigReasonCleanStreakReady    = "clean_streak_ready"
	HedwigReasonHighReturnRate      = "high_return_rate"
	HedwigReasonEvalOrGuard         = "eval_or_guard_incident"
	HedwigReasonSpecConflictSpike   = "spec_conflict_spike"
	HedwigReasonBalanced            = "balanced"
	AgentReliabilityGuardReasonCode = "agent_reliability_guard"

	HedwigReliabilityWindow = 12 * time.Hour

	hedwigMinReturnDecisions = 4
	hedwigHighReturnRatePct  = 35
	hedwigSpecConflictSpike  = 2
	hedwigPromoteMinStreak   = 8
)

// HedwigSignals captures objective agent and code reliability telemetry for control calibration.
type HedwigSignals struct {
	CurrentLevel      string `json:"current_level"`
	RecentDecisions   int    `json:"recent_decisions"`
	RecentReturns     int    `json:"recent_returns"`
	EvalFailures      int    `json:"eval_failures"`
	TestGuardFindings int    `json:"test_guard_findings"`
	SpecTestConflicts int    `json:"spec_test_conflicts"`
	CleanStreak       int    `json:"clean_streak"`
}

// HedwigCalibrationAdvice is the deterministic A0-A4 calibration recommendation for one cycle.
type HedwigCalibrationAdvice struct {
	CurrentLevel   string `json:"current_level"`
	SuggestedLevel string `json:"suggested_level"`
	Direction      string `json:"direction"`
	ReasonCode     string `json:"reason_code"`
	Reason         string `json:"reason"`
}

// AgentReliabilityCheck describes whether objective agent or code incidents pause auto-delegation.
type AgentReliabilityCheck struct {
	BlockAutoDelegation bool     `json:"block_auto_delegation"`
	Reason              string   `json:"reason,omitempty"`
	Reasons             []string `json:"reasons,omitempty"`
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

	if sig.EvalFailures > 0 || sig.TestGuardFindings > 0 {
		return buildDemoteAdvice(
			cur,
			HedwigReasonEvalOrGuard,
			fmt.Sprintf("Зафиксированы инциденты Evaluator (%d) или test-guard (%d)", sig.EvalFailures, sig.TestGuardFindings),
		)
	}
	if sig.SpecTestConflicts >= hedwigSpecConflictSpike {
		return buildDemoteAdvice(
			cur,
			HedwigReasonSpecConflictSpike,
			fmt.Sprintf("Всплеск конфликтов спецификаций и тестов (%d)", sig.SpecTestConflicts),
		)
	}
	if sig.RecentDecisions >= hedwigMinReturnDecisions && sig.RecentReturns > 0 &&
		sig.RecentReturns*100 >= sig.RecentDecisions*hedwigHighReturnRatePct {
		ratePct := float64(sig.RecentReturns) * 100 / float64(sig.RecentDecisions)
		return buildDemoteAdvice(
			cur,
			HedwigReasonHighReturnRate,
			fmt.Sprintf("Высокая доля возвратов (%.0f%% из %d решений)", ratePct, sig.RecentDecisions),
		)
	}

	if sig.CleanStreak >= hedwigPromoteMinStreak &&
		sig.RecentReturns == 0 &&
		sig.EvalFailures == 0 &&
		sig.TestGuardFindings == 0 &&
		sig.SpecTestConflicts == 0 {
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

// EvaluateAgentReliabilityGuard checks whether objective agent/code failures require pausing auto-delegation.
func EvaluateAgentReliabilityGuard(signals HedwigSignals, riskLevel string) AgentReliabilityCheck {
	var codes []string
	var details []string

	if signals.EvalFailures > 0 {
		codes = append(codes, "eval_failures")
		details = append(details, fmt.Sprintf("ошибки Evaluator (%d)", signals.EvalFailures))
	}
	if signals.TestGuardFindings > 0 {
		codes = append(codes, "test_guard_findings")
		details = append(details, fmt.Sprintf("находки test-guard (%d)", signals.TestGuardFindings))
	}
	if signals.SpecTestConflicts > 0 {
		codes = append(codes, "spec_test_conflicts")
		details = append(details, fmt.Sprintf("конфликты спецификаций и тестов (%d)", signals.SpecTestConflicts))
	}
	if signals.RecentDecisions >= hedwigMinReturnDecisions && signals.RecentReturns > 0 &&
		signals.RecentReturns*100 >= signals.RecentDecisions*hedwigHighReturnRatePct {
		codes = append(codes, HedwigReasonHighReturnRate)
		details = append(details, fmt.Sprintf("высокая доля возвратов (%d/%d)", signals.RecentReturns, signals.RecentDecisions))
	}
	if len(codes) == 0 {
		return AgentReliabilityCheck{}
	}

	normRisk := strings.ToLower(strings.TrimSpace(riskLevel))
	if normRisk == string(deskkit.RiskLow) {
		return AgentReliabilityCheck{}
	}

	return AgentReliabilityCheck{
		BlockAutoDelegation: true,
		Reasons:             codes,
		Reason:              fmt.Sprintf("Зафиксированы объективные сбои агента или проверок кода (%s; risk=%s)", strings.Join(details, ", "), nonEmptyRisk(normRisk)),
	}
}

func nonEmptyRisk(normRisk string) string {
	if normRisk == "" {
		return "unknown"
	}
	return normRisk
}

func buildDemoteAdvice(cur, code, detail string) HedwigCalibrationAdvice {
	next := stepControlLevel(cur, -1)
	if next == cur {
		return HedwigCalibrationAdvice{
			CurrentLevel:   cur,
			SuggestedLevel: cur,
			Direction:      HedwigDirectionHold,
			ReasonCode:     code,
			Reason:         fmt.Sprintf("%s: уровень контроля остаётся на минимуме %s", detail, strings.ToUpper(cur)),
		}
	}
	return HedwigCalibrationAdvice{
		CurrentLevel:   cur,
		SuggestedLevel: next,
		Direction:      HedwigDirectionDemote,
		ReasonCode:     code,
		Reason:         fmt.Sprintf("%s: рекомендуется снизить уровень до %s", detail, strings.ToUpper(next)),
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
		if riskpath.Protected(p) || isHedwigCriticalPath(p) {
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
