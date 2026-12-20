package openspec

import (
	"io/fs"

	"vernier/internal/openspec/erosion"
)

const (
	DefaultMaxFuncLines               = erosion.DefaultMaxFuncLines
	DefaultMaxFileLines               = erosion.DefaultMaxFileLines
	DefaultMaxCloneRatio              = erosion.DefaultMaxCloneRatio
	DefaultPreflightErosionWarnLines  = erosion.DefaultPreflightErosionWarnLines
	DefaultPreflightErosionLimitLines = erosion.DefaultPreflightErosionLimitLines
)

type (
	ErosionBudget         = erosion.ErosionBudget
	ErosionViolation      = erosion.ErosionViolation
	ErosionMetrics        = erosion.ErosionMetrics
	ErosionReport         = erosion.ErosionReport
	ErosionScopeMetrics   = erosion.ErosionScopeMetrics
	ErosionScopeBreakdown = erosion.ErosionScopeBreakdown
	ErosionBaseSummary    = erosion.ErosionBaseSummary
	ErosionPolicy         = erosion.ErosionPolicy
	PlanPreflightOptions  = erosion.PlanPreflightOptions
)

func DefaultErosionBudget() ErosionBudget {
	return erosion.DefaultErosionBudget()
}

func CheckErosion(dir string, budget ErosionBudget) (ErosionReport, error) {
	return erosion.CheckErosion(dir, budget)
}

func CheckErosionFS(fsys fs.FS, budget ErosionBudget) (ErosionReport, error) {
	return erosion.CheckErosionFS(fsys, budget)
}

func CompareErosionFS(baseFS, headFS fs.FS, budget ErosionBudget) (ErosionReport, error) {
	return erosion.CompareErosionFS(baseFS, headFS, budget)
}

func ProjectErosionBudget(dir string) (ErosionBudget, error) {
	return erosion.ProjectErosionBudget(dir)
}

func classifyErosionScope(rel string) string {
	return erosion.ClassifyScope(rel)
}
