package openspec

import "vernier/internal/openspec/preflight"

// DetectPlanDependencyWarnings runs static Go type, API handler, OpenAPI/Orval,
// and test-fixture dependency diagnostics for the given plan parts.
func DetectPlanDependencyWarnings(repoDir string, parts []PlanPreflightPart) []PlanPreflightWarning {
	return preflight.DetectPlanDependencyWarnings(repoDir, parts)
}
