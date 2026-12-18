package desk

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"vernier/internal/desk/riskpath"
	"vernier/internal/gitcheck"
)

func policyLevelRank(level string) int {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "L0":
		return 0
	case "L1":
		return 1
	case "L2":
		return 2
	case "L3":
		return 3
	case "L4":
		return 4
	default:
		return -1
	}
}

func maxPolicyLevel(a, b string) string {
	if policyLevelRank(b) > policyLevelRank(a) {
		return strings.ToUpper(strings.TrimSpace(b))
	}
	return strings.ToUpper(strings.TrimSpace(a))
}

func policyMatchPath(pattern, normalizedPath string) bool {
	matched, err := doublestar.Match(pattern, strings.ToLower(normalizedPath))
	return err == nil && matched
}

type ruleMatch struct {
	Rule  PolicyRule
	Paths []string
}

func (p RiskPolicy) effective() RiskPolicy {
	if p.Profile == "" && !p.Invalid && len(p.Rules) == 0 && p.Thresholds.PairMaxLines == 0 {
		return DefaultRiskPolicy()
	}
	out := p
	if out.Profile == "" {
		out.Profile = defaultPolicyProfile
	}
	base := standardPolicyThresholds()
	if out.Invalid || out.Profile == strictPolicyProfile || out.Profile == failClosedPolicyProfile {
		base = strictPolicyThresholds()
	}
	if out.Thresholds.LowMaxFiles <= 0 || out.Thresholds.LowMaxFiles > base.LowMaxFiles {
		out.Thresholds.LowMaxFiles = base.LowMaxFiles
	}
	if out.Thresholds.LowMaxLines <= 0 || out.Thresholds.LowMaxLines > base.LowMaxLines {
		out.Thresholds.LowMaxLines = base.LowMaxLines
	}
	if out.Thresholds.HighMinFiles <= 0 || out.Thresholds.HighMinFiles > base.HighMinFiles {
		out.Thresholds.HighMinFiles = base.HighMinFiles
	}
	if out.Thresholds.HighMinLines <= 0 || out.Thresholds.HighMinLines > base.HighMinLines {
		out.Thresholds.HighMinLines = base.HighMinLines
	}
	if out.Thresholds.PairMaxLines <= 0 || out.Thresholds.PairMaxLines > base.PairMaxLines {
		out.Thresholds.PairMaxLines = base.PairMaxLines
	}
	hasFloor := false
	for _, r := range out.Rules {
		if r.BuiltInFloor {
			hasFloor = true
			break
		}
	}
	if !hasFloor {
		out.Rules = append(builtInFloorRules(), out.Rules...)
	}
	return out
}

func (p RiskPolicy) matchRules(normPaths []string) []ruleMatch {
	var matches []ruleMatch
	for _, rule := range p.Rules {
		var hit []string
		for _, np := range normPaths {
			for _, pat := range rule.Patterns {
				if policyMatchPath(pat, np) {
					hit = append(hit, np)
					break
				}
			}
		}
		if len(hit) > 0 {
			slices.Sort(hit)
			matches = append(matches, ruleMatch{Rule: rule, Paths: hit})
		}
	}
	return matches
}

func isProtectedContractPath(raw string) bool {
	p := strings.TrimPrefix(path.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")), "./")
	lower := strings.ToLower(p)
	return lower == "openspec/architecture.yaml" ||
		strings.HasPrefix(lower, "openspec/") ||
		strings.HasPrefix(lower, "docs/adr/")
}

type pairEscalationResult struct {
	Reasons       []string
	PolicyProfile string
	Level         string
}

func evaluatePairEscalation(
	part string,
	tgReport gitcheck.TestWeakeningReport,
	stats gitcheck.DiffStats,
	statsErr error,
	req pairFinishRequest,
	policy RiskPolicy,
) pairEscalationResult {
	eff := policy.effective()
	res := pairEscalationResult{PolicyProfile: eff.Profile}
	addReason := func(level, msg string) {
		res.Reasons = append(res.Reasons, msg)
		res.Level = maxPolicyLevel(res.Level, level)
	}

	if eff.Invalid {
		addReason("L3", fmt.Sprintf("ошибка %s (fail-closed, профиль %s, уровень L3): %s", repoPolicyRelPath, eff.Profile, eff.ParseError))
	}
	if !tgReport.Passed {
		addReason("L2", formatTestGuardError(part, tgReport))
	}
	if statsErr != nil {
		addReason("L2", "не удалось измерить статистику diff: "+statsErr.Error())
	} else {
		evaluatePairDiffEscalation(stats, eff, addReason)
	}
	if !req.ChecksPassed {
		addReason("L2", "проверки не пройдены (checks_passed=false)")
	}
	if req.ReflexionOK != nil && !*req.ReflexionOK {
		addReason("L2", "проверка архитектурного дрейфа (reflexion) не пройдена")
	}
	if req.EscalationOverride {
		addReason("L2", "оператор запросил ручную эскалацию в Почту")
	}
	return res
}

func evaluatePairDiffEscalation(stats gitcheck.DiffStats, eff RiskPolicy, addReason func(level, msg string)) {
	norm := riskpath.Normalize(stats.Paths)
	matches := eff.matchRules(norm)
	var protectedContracts []string
	var criticalZones []string
	criticalLevel := "L3"
	for _, m := range matches {
		if !m.Rule.EscalatePair {
			continue
		}
		lvl := maxPolicyLevel(m.Rule.Level, "L2")
		switch m.Rule.Name {
		case "floor:openspec", "floor:adr", "floor:architecture":
			protectedContracts = append(protectedContracts, m.Paths...)
			if m.Rule.Name == "floor:architecture" {
				criticalLevel = maxPolicyLevel(criticalLevel, lvl)
			}
		case "floor:sql-migrations", "floor:security-hooks", "floor:gitcheck", "floor:policy-config":
			criticalZones = append(criticalZones, m.Paths...)
			criticalLevel = maxPolicyLevel(criticalLevel, lvl)
		default:
			label := m.Rule.Reason
			if label == "" {
				label = fmt.Sprintf("правило политики %s", m.Rule.Name)
			}
			addReason(lvl, fmt.Sprintf("%s (%s) [профиль %s, уровень %s]", label, strings.Join(m.Paths, ", "), eff.Profile, lvl))
		}
	}
	if len(protectedContracts) > 0 {
		protectedContracts = riskpath.Normalize(protectedContracts)
		lvl := "L2"
		if slices.Contains(protectedContracts, "openspec/architecture.yaml") {
			lvl = "L3"
		}
		addReason(lvl, fmt.Sprintf("затронуты защищённые контракты (%s) [профиль %s, уровень %s]", strings.Join(protectedContracts, ", "), eff.Profile, lvl))
	}
	if len(criticalZones) > 0 {
		criticalZones = riskpath.Normalize(criticalZones)
		addReason(criticalLevel, fmt.Sprintf("затронуты критичные зоны безопасности/миграций (%s) [профиль %s, уровень %s]", strings.Join(criticalZones, ", "), eff.Profile, criticalLevel))
	}

	risk := resultRiskWithPolicy(stats, eff)
	if stats.Lines > eff.Thresholds.PairMaxLines {
		lvl := maxPolicyLevel(risk.PolicyLevel, "L2")
		if risk.Tier == RiskHigh {
			lvl = maxPolicyLevel(lvl, "L3")
		}
		addReason(lvl, fmt.Sprintf("объём изменений превышает порог pair-режима (%d > %d строк) [профиль %s, уровень %s]", stats.Lines, eff.Thresholds.PairMaxLines, eff.Profile, lvl))
	} else if risk.Tier == RiskHigh && len(criticalZones) == 0 && !eff.Invalid {
		lvl := maxPolicyLevel(risk.PolicyLevel, "L3")
		addReason(lvl, fmt.Sprintf("высокий риск изменений [профиль %s, уровень %s]: %s", eff.Profile, lvl, strings.Join(risk.Reasons, "; ")))
	}
}
