package reviewpolicy

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"vernier/internal/openspec"
)

const (
	PlanPreflightModeWarn  = "warn"
	PlanPreflightModeBlock = "block"
)

// PlanCouplingRule defines a declarative co-change rule in .vernier/policy.yaml.
type PlanCouplingRule struct {
	Name    string
	When    []string
	Suggest []string
	Reason  string
}

type rawPlanCouplingConfig struct {
	Name    string   `yaml:"name"`
	When    []string `yaml:"when"`
	Suggest []string `yaml:"suggest"`
	Reason  string   `yaml:"reason"`
}

func parsePlanPreflightConfig(rawMode string, rawRules []rawPlanCouplingConfig) (string, []PlanCouplingRule, error) {
	mode := strings.ToLower(strings.TrimSpace(rawMode))
	switch mode {
	case "", PlanPreflightModeWarn:
		mode = PlanPreflightModeWarn
	case PlanPreflightModeBlock:
		// valid
	default:
		return "", nil, fmt.Errorf("неизвестный режим plan_preflight %q (допустимы: warn, block)", rawMode)
	}
	if len(rawRules) == 0 {
		return mode, nil, nil
	}
	out := make([]PlanCouplingRule, 0, len(rawRules))
	for i, r := range rawRules {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = fmt.Sprintf("plan-coupling-%d", i+1)
		}
		if len(r.When) == 0 {
			return "", nil, fmt.Errorf("правило plan_coupling %q: укажите хотя бы один шаблон в when", name)
		}
		if len(r.Suggest) == 0 {
			return "", nil, fmt.Errorf("правило plan_coupling %q: укажите хотя бы один путь в suggest", name)
		}
		whenPats := make([]string, 0, len(r.When))
		for _, rawPat := range r.When {
			pat := normalizePolicyPattern(rawPat)
			if pat == "" || !doublestar.ValidatePattern(pat) {
				return "", nil, fmt.Errorf("правило plan_coupling %q: некорректный glob-шаблон when %q", name, rawPat)
			}
			whenPats = append(whenPats, pat)
		}
		suggests := make([]string, 0, len(r.Suggest))
		for _, rawSug := range r.Suggest {
			sug := cleanCouplingSuggest(rawSug)
			if sug == "" {
				return "", nil, fmt.Errorf("правило plan_coupling %q: пустой путь в suggest", name)
			}
			if !slices.Contains(suggests, sug) {
				suggests = append(suggests, sug)
			}
		}
		out = append(out, PlanCouplingRule{
			Name:    name,
			When:    whenPats,
			Suggest: suggests,
			Reason:  strings.TrimSpace(r.Reason),
		})
	}
	return mode, out, nil
}

func cleanCouplingSuggest(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	isDir := strings.HasSuffix(s, "/")
	s = strings.TrimPrefix(path.Clean(strings.TrimSuffix(s, "/")), "./")
	if s == "" || s == "." || s == ".." || strings.HasPrefix(s, "../") {
		return ""
	}
	if isDir {
		return s + "/"
	}
	return s
}

// EffectivePlanPreflight returns the normalized plan_preflight mode ("warn" or "block").
func (p RiskPolicy) EffectivePlanPreflight() string {
	if strings.EqualFold(strings.TrimSpace(p.PlanPreflight), PlanPreflightModeBlock) {
		return PlanPreflightModeBlock
	}
	return PlanPreflightModeWarn
}

// EvaluatePolicyCoupling checks declarative plan_coupling rules against plannedPaths for one part.
func EvaluatePolicyCoupling(rules []PlanCouplingRule, part string, plannedPaths []string) []openspec.PlanPreflightWarning {
	if len(rules) == 0 || len(plannedPaths) == 0 {
		return nil
	}
	normPaths := make([]string, 0, len(plannedPaths))
	for _, raw := range plannedPaths {
		p := cleanCouplingSuggest(raw)
		if p != "" {
			normPaths = append(normPaths, p)
		}
	}
	if len(normPaths) == 0 {
		return nil
	}

	var warnings []openspec.PlanPreflightWarning
	for _, rule := range rules {
		matchedTrigger := ""
		for _, np := range normPaths {
			target := strings.TrimSuffix(np, "/")
			for _, pat := range rule.When {
				if policyMatchPath(pat, target) || policyMatchPath(pat, np) {
					matchedTrigger = np
					break
				}
			}
			if matchedTrigger != "" {
				break
			}
		}
		if matchedTrigger == "" {
			continue
		}
		var missing []string
		for _, sug := range rule.Suggest {
			if !isCouplingSuggestCovered(sug, normPaths) {
				missing = append(missing, sug)
			}
		}
		if len(missing) == 0 {
			continue
		}
		msg := fmt.Sprintf("Политика: правило %s (%s): возможно забыты связанные пути: %s", rule.Name, matchedTrigger, strings.Join(missing, ", "))
		if rule.Reason != "" {
			msg = fmt.Sprintf("Политика: %s (%s): возможно забыты связанные пути: %s", rule.Reason, matchedTrigger, strings.Join(missing, ", "))
		}
		warnings = append(warnings, openspec.PlanPreflightWarning{
			Code:       "missing_coupled_paths",
			Part:       part,
			Path:       matchedTrigger,
			Candidates: missing,
			Message:    msg,
			Suggestion: fmt.Sprintf("добавьте связанные пути в -path (%s) или убедитесь, что они не требуют правок", strings.Join(missing, ", ")),
		})
	}
	return warnings
}

func isCouplingSuggestCovered(suggest string, planned []string) bool {
	sugLower := strings.ToLower(strings.TrimSuffix(suggest, "/"))
	sugIsDir := strings.HasSuffix(suggest, "/")
	sugHasGlob := strings.ContainsAny(suggest, "*?[")
	sugPat := normalizePolicyPattern(suggest)

	for _, p := range planned {
		pClean := strings.TrimSuffix(p, "/")
		pLower := strings.ToLower(pClean)
		pIsDir := strings.HasSuffix(p, "/")

		if pLower == sugLower {
			return true
		}
		// Planned directory encloses suggested path
		if pIsDir && strings.HasPrefix(sugLower, pLower+"/") {
			return true
		}
		// Suggested directory is satisfied by any planned file inside it
		if sugIsDir && strings.HasPrefix(pLower, sugLower+"/") {
			return true
		}
		// Glob suggest (e.g. internal/desk/sql/queries/probe_*.sql)
		if sugHasGlob && policyMatchPath(sugPat, pClean) {
			return true
		}
	}
	return false
}
