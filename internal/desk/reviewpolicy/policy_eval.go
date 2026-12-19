package reviewpolicy

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/riskpath"
	"vernier/internal/gitcheck"
)

func PolicyLevelRank(level string) int {
	norm, ok := deskkit.NormalizeGateStage(level)
	if !ok {
		return -1
	}
	switch norm {
	case "A0":
		return 0
	case "A1":
		return 1
	case "A2":
		return 2
	case "A3":
		return 3
	case "A4":
		return 4
	default:
		return -1
	}
}

func MaxPolicyLevel(a, b string) string {
	normA, okA := deskkit.NormalizeGateStage(a)
	normB, okB := deskkit.NormalizeGateStage(b)
	if PolicyLevelRank(b) > PolicyLevelRank(a) {
		if okB {
			return normB
		}
		return strings.ToUpper(strings.TrimSpace(b))
	}
	if okA {
		return normA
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

func (p RiskPolicy) Effective() RiskPolicy {
	if p.Profile == "" && !p.Invalid && len(p.Rules) == 0 && p.Thresholds.PairMaxLines == 0 {
		return DefaultRiskPolicy()
	}
	out := p
	if out.Profile == "" {
		out.Profile = DefaultPolicyProfile
	}
	base := StandardPolicyThresholds()
	if out.Invalid || out.Profile == StrictPolicyProfile || out.Profile == FailClosedPolicyProfile {
		base = StrictPolicyThresholds()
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

func EvaluatePairDiffEscalation(stats gitcheck.DiffStats, eff RiskPolicy, addReason func(level, msg string)) {
	norm := riskpath.Normalize(stats.Paths)
	matches := eff.matchRules(norm)
	var protectedContracts []string
	var criticalZones []string
	criticalLevel := "A3"
	for _, m := range matches {
		if !m.Rule.EscalatePair {
			continue
		}
		lvl := MaxPolicyLevel(m.Rule.Level, "A2")
		switch m.Rule.Name {
		case "floor:openspec", "floor:adr", "floor:architecture":
			protectedContracts = append(protectedContracts, m.Paths...)
			if m.Rule.Name == "floor:architecture" {
				criticalLevel = MaxPolicyLevel(criticalLevel, lvl)
			}
		case "floor:sql-migrations", "floor:security-hooks", "floor:gitcheck", "floor:policy-config":
			criticalZones = append(criticalZones, m.Paths...)
			criticalLevel = MaxPolicyLevel(criticalLevel, lvl)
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
		lvl := "A2"
		if slices.Contains(protectedContracts, "openspec/architecture.yaml") {
			lvl = "A3"
		}
		addReason(lvl, fmt.Sprintf("затронуты защищённые контракты (%s) [профиль %s, уровень %s]", strings.Join(protectedContracts, ", "), eff.Profile, lvl))
	}
	if len(criticalZones) > 0 {
		criticalZones = riskpath.Normalize(criticalZones)
		addReason(criticalLevel, fmt.Sprintf("затронуты критичные зоны безопасности/миграций (%s) [профиль %s, уровень %s]", strings.Join(criticalZones, ", "), eff.Profile, criticalLevel))
	}

	risk := ResultRiskWithPolicy(stats, eff)
	if stats.Lines > eff.Thresholds.PairMaxLines {
		lvl := MaxPolicyLevel(risk.PolicyLevel, "A2")
		if risk.Tier == RiskHigh {
			lvl = MaxPolicyLevel(lvl, "A3")
		}
		addReason(lvl, fmt.Sprintf("объём изменений превышает порог pair-режима (%d > %d строк) [профиль %s, уровень %s]", stats.Lines, eff.Thresholds.PairMaxLines, eff.Profile, lvl))
	} else if risk.Tier == RiskHigh && len(criticalZones) == 0 && !eff.Invalid {
		lvl := MaxPolicyLevel(risk.PolicyLevel, "A3")
		addReason(lvl, fmt.Sprintf("высокий риск изменений [профиль %s, уровень %s]: %s", eff.Profile, lvl, strings.Join(risk.Reasons, "; ")))
	}
}
