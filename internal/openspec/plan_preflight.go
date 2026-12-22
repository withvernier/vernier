package openspec

import "vernier/internal/openspec/preflight"

const (
	OversizedPlanPartCode       = preflight.OversizedPlanPartCode
	MixedPartConcernsCode       = preflight.MixedPartConcernsCode
	DefaultMaxProdPathsPerPart  = preflight.DefaultMaxProdPathsPerPart
	DefaultMaxTotalPathsPerPart = preflight.DefaultMaxTotalPathsPerPart
)

type (
	PlanPreflightWarning = preflight.PlanPreflightWarning
	PlanPreflightPart    = preflight.PlanPreflightPart
)

// RunPlanPreflight runs deterministic static checks over plan/proposal paths:
// ghost_path_typo, erosion_headroom_low, missing_c4_manifest, and missing code/API/contract dependencies.
func RunPlanPreflight(repoDir string, parts []PlanPreflightPart, opts PlanPreflightOptions) []PlanPreflightWarning {
	return preflight.RunPlanPreflight(repoDir, parts, opts)
}

// LevenshteinDistance computes the rune-level edit distance between ar and br.
func LevenshteinDistance(ar, br []rune) int {
	return preflight.LevenshteinDistance(ar, br)
}

type depAnalysisCtx struct {
	fileBytes map[string][]byte
}

func readGoModulePath(ctx *depAnalysisCtx) string {
	return preflight.ReadGoModulePathBytes(ctx.fileBytes["go.mod"])
}
