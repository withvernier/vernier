package transaction

import (
	"fmt"
	"slices"

	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

// MergePairDiffStatsPaths adds all per-commit touched paths from a pair range into stats.Paths
// so protected zones and A3 rules evaluate every file touched anywhere in base..tip.
func MergePairDiffStatsPaths(stats gitcheck.DiffStats, touched []string) gitcheck.DiffStats {
	if len(touched) == 0 {
		return stats
	}
	seen := make(map[string]bool, len(stats.Paths)+len(touched))
	merged := make([]string, 0, len(stats.Paths)+len(touched))
	for _, p := range stats.Paths {
		if !seen[p] {
			seen[p] = true
			merged = append(merged, p)
		}
	}
	for _, p := range touched {
		if !seen[p] {
			seen[p] = true
			merged = append(merged, p)
		}
	}
	slices.Sort(merged)
	stats.Paths = merged
	return stats
}

type PairEscalationResult struct {
	Reasons       []string
	PolicyProfile string
	Level         string
}

func EvaluatePairEscalation(
	part string,
	tgReport gitcheck.TestWeakeningReport,
	stats gitcheck.DiffStats,
	statsErr error,
	req PairFinishRequest,
	policy reviewpolicy.RiskPolicy,
) PairEscalationResult {
	eff := policy.Effective()
	res := PairEscalationResult{PolicyProfile: eff.Profile}
	addReason := func(level, msg string) {
		res.Reasons = append(res.Reasons, msg)
		res.Level = reviewpolicy.MaxPolicyLevel(res.Level, level)
	}

	if eff.Invalid {
		addReason("A3", fmt.Sprintf("ошибка %s (fail-closed, профиль %s, уровень A3): %s", reviewpolicy.RepoPolicyRelPath, eff.Profile, eff.ParseError))
	}
	if !tgReport.Passed {
		addReason("A2", FormatTestGuardError(part, tgReport))
	}
	if statsErr != nil {
		addReason("A2", "не удалось измерить статистику diff: "+statsErr.Error())
	} else {
		reviewpolicy.EvaluatePairDiffEscalation(stats, eff, addReason)
	}
	if !req.ChecksPassed {
		addReason("A2", "проверки не пройдены (checks_passed=false)")
	}
	if req.ReflexionOK != nil && !*req.ReflexionOK {
		addReason("A2", "проверка архитектурного дрейфа (reflexion) не пройдена")
	}
	if req.EscalationOverride {
		addReason("A2", "оператор запросил ручную эскалацию в Почту")
	}
	return res
}
