package desk

import (
	"encoding/json"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

func resultRisk(stats gitcheck.DiffStats) RiskProfile {
	return resultRiskWithPolicy(stats, DefaultRiskPolicy())
}

func resultRiskWithPolicy(stats gitcheck.DiffStats, policy RiskPolicy) RiskProfile {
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

func jsonPathsToStrings(v any) []string {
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

// Store the assessment with the immutable request so reads never depend on the checkout.
func (w work) saveResultRisk(c Command, request int64, repo gitcheck.Repository) error {
	q := dbgen.New(w.Tx)
	var base string
	var scope []string
	if c.Run > 0 {
		row, err := q.ResultRiskGetRunBaseScope(w.Context, dbgen.ResultRiskGetRunBaseScopeParams{
			ID:     c.Run,
			TaskID: c.Task,
			Part:   c.Part,
		})
		if err != nil {
			return err
		}
		base = row.BaseSha
		scope = jsonPathsToStrings(row.Paths)
	}
	stats, err := repo.DiffStats(w.Context, base, c.SHA)
	if err != nil {
		stats = gitcheck.DiffStats{Paths: scope, Unknown: true}
	}
	policy := LoadRepoPolicy(repo.Path)
	body, err := json.Marshal(resultRiskWithPolicy(stats, policy))
	if err != nil {
		return err
	}
	return q.ResultRiskInsert(w.Context, dbgen.ResultRiskInsertParams{
		RequestID: request,
		Profile:   json.RawMessage(body),
	})
}
