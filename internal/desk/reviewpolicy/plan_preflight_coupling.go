package reviewpolicy

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
)

const GitHistoryUnavailable = "git_history_unavailable"

func GitPreflightWarnings(ctx context.Context, repoPath string, part openspec.PlanPreflightPart, policy []openspec.PlanPreflightWarning) []openspec.PlanPreflightWarning {
	if err := ctx.Err(); err != nil {
		return []openspec.PlanPreflightWarning{gitHistoryDiagnostic(part, err)}
	}
	coupled, err := gitcheck.DetectGitCoupling(ctx, repoPath, part.Paths, gitcheck.CouplingOptions{})
	if ctx.Err() != nil {
		return []openspec.PlanPreflightWarning{gitHistoryDiagnostic(part, ctx.Err())}
	}
	if err != nil {
		return []openspec.PlanPreflightWarning{gitHistoryDiagnostic(part, err)}
	}
	if len(coupled) == 0 {
		return nil
	}

	suggestions := collectCoveredCouplingSuggestions(repoPath, part, policy)
	bySource := make(map[string][]gitcheck.CoupledPath)
	var sources []string
	for _, entry := range coupled {
		if slices.ContainsFunc(suggestions, func(suggest string) bool {
			return isCouplingSuggestCovered(suggest, []string{entry.Target})
		}) {
			continue
		}
		if _, ok := bySource[entry.Source]; !ok {
			sources = append(sources, entry.Source)
		}
		bySource[entry.Source] = append(bySource[entry.Source], entry)
	}

	var warnings []openspec.PlanPreflightWarning
	for _, source := range sources {
		entries := bySource[source]
		candidates := make([]string, 0, len(entries))
		details := make([]string, 0, len(entries))
		for _, entry := range entries {
			candidates = append(candidates, entry.Target)
			pct := int(math.Round(entry.Confidence * 100))
			details = append(details, fmt.Sprintf("%s (%d%%, %d/%d коммитов)", entry.Target, pct, entry.CoCommits, entry.SourceCommits))
		}
		warnings = append(warnings, openspec.PlanPreflightWarning{
			Code:       "missing_coupled_paths",
			Part:       part.Part,
			Path:       source,
			Candidates: candidates,
			Message:    fmt.Sprintf("История Git: по git log с %s часто меняются: %s", source, strings.Join(details, ", ")),
			Suggestion: fmt.Sprintf("проверьте, нужно ли добавить в -path: %s", strings.Join(candidates, ", ")),
		})
	}
	return warnings
}

func collectCoveredCouplingSuggestions(repoPath string, part openspec.PlanPreflightPart, policy []openspec.PlanPreflightWarning) []string {
	var suggestions []string
	for _, warning := range policy {
		suggestions = append(suggestions, warning.Candidates...)
	}
	for _, warning := range openspec.DetectPlanDependencyWarnings(repoPath, []openspec.PlanPreflightPart{part}) {
		suggestions = append(suggestions, warning.Candidates...)
	}
	return suggestions
}

func gitHistoryDiagnostic(part openspec.PlanPreflightPart, err error) openspec.PlanPreflightWarning {
	message := "История Git недоступна для проверки совместных изменений"
	switch {
	case errors.Is(err, context.Canceled):
		message = "Проверка совместных изменений по истории Git отменена"
	case errors.Is(err, context.DeadlineExceeded):
		message = "Истекло время проверки совместных изменений по истории Git"
	}
	return openspec.PlanPreflightWarning{
		Code: GitHistoryUnavailable, Part: part.Part, Message: message,
	}
}
