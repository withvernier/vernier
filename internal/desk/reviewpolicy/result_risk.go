package reviewpolicy

import (
	"encoding/json"

	"vernier/internal/gitcheck"
)

func ResultRisk(stats gitcheck.DiffStats) RiskProfile {
	return ResultRiskWithPolicy(stats, DefaultRiskPolicy())
}

func ResultRiskWithPolicy(stats gitcheck.DiffStats, policy RiskPolicy) RiskProfile {
	// Count numeric bundle changes for routing, but report only measured source lines.
	p := AssessRiskWithPolicy(stats.Paths, stats.Lines+stats.BuiltLines, policy)
	p.ChangedLines = stats.Lines
	p.MeasuredFiles, p.Added, p.Removed = stats.MeasuredFiles, stats.Added, stats.Removed
	p.BuiltPaths, p.UnmeasuredPaths = stats.BuiltPaths, stats.UnmeasuredPaths
	if !stats.Unknown && len(p.BuiltPaths) == 0 && len(p.UnmeasuredPaths) == 0 {
		p.Source = "measured"
		return p
	}
	p.Source = "unknown"
	if p.Tier != RiskHigh {
		p.Tier, p.Route, p.LightweightEligible = RiskMedium, RouteStandard, false
		p.Reasons = []string{"Объём не определён. Требуется стандартная проверка."}
	} else {
		p.Reasons = append(p.Reasons, "Полный объём изменений неизвестен.")
	}
	return p
}

func JSONPathsToStrings(v any) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []byte:
		var out []string
		_ = json.Unmarshal(x, &out)
		return out
	case json.RawMessage:
		var out []string
		_ = json.Unmarshal(x, &out)
		return out
	case string:
		var out []string
		_ = json.Unmarshal([]byte(x), &out)
		return out
	default:
		return nil
	}
}
