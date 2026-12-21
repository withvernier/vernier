package erosion

import (
	"fmt"

	"vernier/internal/langast"
	"vernier/internal/openspec/core"
)

// RemediationForErosion builds an actionable Remediation for one ErosionViolation.
func RemediationForErosion(v ErosionViolation, budget ErosionBudget) *core.Remediation {
	growthSuffix := ""
	if v.Status == "grown" && v.BaseActual != nil {
		if v.Metric == "clone_ratio" {
			growthSuffix = fmt.Sprintf(" (grew from %.4f)", *v.BaseActual)
		} else {
			growthSuffix = fmt.Sprintf(" (grew from %.0f)", *v.BaseActual)
		}
	}
	switch v.Metric {
	case "func_lines":
		target := v.File
		if v.Symbol != "" {
			target = v.Symbol + " in " + v.File
		}
		return &core.Remediation{
			Violation:       fmt.Sprintf("function %s has %.0f lines (limit %d)%s", target, v.Actual, budget.MaxFuncLines, growthSuffix),
			RuleID:          "arch.func-too-long",
			AllowedBoundary: fmt.Sprintf("max_func_lines <= %d", budget.MaxFuncLines),
			RemediationHint: fmt.Sprintf("Extract cohesive helper functions from %s so every function stays within %d lines.", target, budget.MaxFuncLines),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	case "func_nesting":
		target := v.File
		if v.Symbol != "" {
			target = v.Symbol + " in " + v.File
		}
		return &core.Remediation{
			Violation:       fmt.Sprintf("function %s has control-flow nesting depth %.0f (limit %d)%s", target, v.Actual, budget.MaxNesting, growthSuffix),
			RuleID:          "arch.func-too-nested",
			AllowedBoundary: fmt.Sprintf("max_nesting <= %d", budget.MaxNesting),
			RemediationHint: fmt.Sprintf("Flatten nested branches in %s using early returns or helper functions so nesting stays within %d.", target, budget.MaxNesting),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	case metricFuncCognitiveComplexity:
		target := v.File
		if v.Symbol != "" {
			target = v.Symbol + " in " + v.File
		}
		return &core.Remediation{
			Violation:       fmt.Sprintf("когнитивная сложность функции %s равна %.0f (лимит %d)%s", target, v.Actual, budget.MaxCognitiveComplexity, growthSuffix),
			RuleID:          "arch.func-too-complex",
			AllowedBoundary: fmt.Sprintf("max_cognitive_complexity <= %d", budget.MaxCognitiveComplexity),
			RemediationHint: fmt.Sprintf("Упростите ветвления в %s с помощью ранних возвратов, выделения вспомогательных функций или упрощения логических выражений, чтобы когнитивная сложность не превышала %d.", target, budget.MaxCognitiveComplexity),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	case "file_lines":
		return &core.Remediation{
			Violation:       fmt.Sprintf("file %s has %.0f lines (limit %d)%s", v.File, v.Actual, budget.MaxFileLines, growthSuffix),
			RuleID:          "arch.file-too-long",
			AllowedBoundary: fmt.Sprintf("max_file_lines <= %d", budget.MaxFileLines),
			RemediationHint: fmt.Sprintf("Split %s into smaller cohesive files within the same package (or exclude generated files via %s).", v.File, core.CtxIgnoreFile),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	case "clone_ratio":
		violation := fmt.Sprintf("clone ratio %.4f exceeds limit %.4f%s", v.Actual, budget.MaxCloneRatio, growthSuffix)
		if v.Detail != "" {
			violation += " (" + v.Detail + ")"
		}
		return &core.Remediation{
			Violation:       violation,
			RuleID:          "arch.clone-ratio",
			AllowedBoundary: fmt.Sprintf("max_clone_ratio <= %.4f", budget.MaxCloneRatio),
			RemediationHint: fmt.Sprintf("Consolidate duplicated logic into shared helper functions across the reported files (or ignore generated code in %s).", core.CtxIgnoreFile),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	case "parse_error":
		langLabel := langast.DisplayName(langast.Language(v.Language))
		if v.Language == "" {
			langLabel = langast.DisplayName(langast.DetectByPath(v.File))
		}
		violation := fmt.Sprintf("%s parse error in %s", langLabel, v.File)
		if v.Detail != "" {
			violation += ": " + v.Detail
		}
		return &core.Remediation{
			Violation:       violation,
			RuleID:          "arch.parse-error",
			AllowedBoundary: fmt.Sprintf("valid %s source syntax", langLabel),
			RemediationHint: fmt.Sprintf("Fix the %s syntax error in %s before re-running architecture erosion checks.", langLabel, v.File),
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	default:
		return &core.Remediation{
			Violation:       fmt.Sprintf("erosion violation %s in %s", v.Metric, v.File),
			RuleID:          "arch.erosion-violation",
			AllowedBoundary: "within configured erosion budget",
			RemediationHint: "Reduce complexity or duplication to stay within the configured erosion budget.",
			NextCmd:         "vrn agent arch check -erosion -base main",
		}
	}
}
