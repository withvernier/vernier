package preflight

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"vernier/internal/openspec/core"
	"vernier/internal/openspec/erosion"
)

const (
	OversizedPlanPartCode       = "oversized_plan_part"
	MixedPartConcernsCode       = "mixed_part_concerns"
	DefaultMaxProdPathsPerPart  = 8
	DefaultMaxTotalPathsPerPart = 15
)

type partPathSummary struct {
	firstPath  string
	totalCount int
	prodPaths  []string
}

func checkPartGranularity(repoDir string, parts []PlanPreflightPart) []PlanPreflightWarning {
	arch, err := core.LoadArchitecture(repoDir)
	hasArch := err == nil && len(arch.Components) > 0
	var compContainer map[string]string
	if hasArch {
		compContainer = make(map[string]string, len(arch.Components))
		for _, comp := range arch.Components {
			compContainer[comp.ID] = comp.Container
		}
	}

	var warnings []PlanPreflightWarning
	for _, part := range parts {
		summary := summarizePartPaths(part.Paths)
		if summary.totalCount == 0 {
			continue
		}
		if w, ok := checkOversizedPart(part.Part, summary); ok {
			warnings = append(warnings, w)
		}
		if w, ok := checkMixedPartConcerns(part.Part, summary, arch, hasArch, compContainer); ok {
			warnings = append(warnings, w)
		}
	}
	return warnings
}

func summarizePartPaths(rawPaths []string) partPathSummary {
	seen := make(map[string]bool, len(rawPaths))
	var summary partPathSummary
	for _, raw := range rawPaths {
		clean, _ := normalizePreflightPath(raw)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		if summary.firstPath == "" {
			summary.firstPath = raw
		}
		summary.totalCount++
		if erosion.ClassifyScope(clean) != "test" {
			summary.prodPaths = append(summary.prodPaths, clean)
		}
	}
	return summary
}

func checkOversizedPart(partKey string, summary partPathSummary) (PlanPreflightWarning, bool) {
	prodCount := len(summary.prodPaths)
	if prodCount < DefaultMaxProdPathsPerPart && summary.totalCount < DefaultMaxTotalPathsPerPart {
		return PlanPreflightWarning{}, false
	}
	fileCount := prodCount
	if fileCount == 0 {
		fileCount = summary.totalCount
	}
	return PlanPreflightWarning{
		Code:      OversizedPlanPartCode,
		Part:      partKey,
		Path:      summary.firstPath,
		FileCount: fileCount,
		Message: fmt.Sprintf(
			"Проверка гранулярности: часть %s охватывает %d production-путей (%d всего, порог: %d prod / %d всего) — слишком крупная часть усложняет ревью и повышает риск откатов",
			partKey, prodCount, summary.totalCount, DefaultMaxProdPathsPerPart, DefaultMaxTotalPathsPerPart,
		),
		Suggestion: "разбейте задачу на независимые или зависимые части R1..Rk (-row ... -depends R1) по слоям, C4-компонентам или уровню риска",
	}, true
}

func checkMixedPartConcerns(
	partKey string,
	summary partPathSummary,
	arch core.Architecture,
	hasArch bool,
	compContainer map[string]string,
) (PlanPreflightWarning, bool) {
	if len(summary.prodPaths) == 0 {
		return PlanPreflightWarning{}, false
	}
	componentCounts, containerCounts := resolvePartC4Clusters(arch, hasArch, compContainer, summary.prodPaths)
	securityCount, i18nDocsCount := countPartRiskLayers(summary.prodPaths)

	multiContainer := len(containerCounts) >= 2
	multiComponent := len(componentCounts) >= 3
	mixedLayers := securityCount > 0 && i18nDocsCount > 0
	if !multiContainer && !multiComponent && !mixedLayers {
		return PlanPreflightWarning{}, false
	}

	candidates := formatConcernCandidates(containerCounts, componentCounts, multiContainer, multiComponent, securityCount, i18nDocsCount)
	reasons := formatConcernReasons(len(containerCounts), len(componentCounts), multiContainer, multiComponent, mixedLayers)
	return PlanPreflightWarning{
		Code:       MixedPartConcernsCode,
		Part:       partKey,
		Path:       summary.firstPath,
		Candidates: candidates,
		Message: fmt.Sprintf(
			"Проверка гранулярности: часть %s смешивает несвязанные зоны (%s) — разделите изменения по независимым слоям и компонентам",
			partKey, strings.Join(reasons, "; "),
		),
		Suggestion: "разбейте часть на независимые или зависимые части R1..Rk (-row ... -depends R1), разводя C4-контейнеры/компоненты и слои security/schema vs i18n/docs",
	}, true
}

func resolvePartC4Clusters(
	arch core.Architecture,
	hasArch bool,
	compContainer map[string]string,
	prodPaths []string,
) (map[string]int, map[string]int) {
	if !hasArch || len(prodPaths) == 0 {
		return nil, nil
	}
	hints := core.ResolvePathHints(arch, prodPaths)
	if len(hints) == 0 {
		return nil, nil
	}
	componentCounts := make(map[string]int, len(hints))
	containerPaths := make(map[string]map[string]struct{})
	for _, h := range hints {
		if h.Component == "" || len(h.Matched) == 0 {
			continue
		}
		componentCounts[h.Component] = len(h.Matched)
		container := h.Container
		if container == "" {
			container = compContainer[h.Component]
		}
		if container == "" {
			continue
		}
		set := containerPaths[container]
		if set == nil {
			set = make(map[string]struct{}, len(h.Matched))
			containerPaths[container] = set
		}
		for _, m := range h.Matched {
			set[m] = struct{}{}
		}
	}
	containerCounts := make(map[string]int, len(containerPaths))
	for id, set := range containerPaths {
		containerCounts[id] = len(set)
	}
	return componentCounts, containerCounts
}

func countPartRiskLayers(prodPaths []string) (securityCount, i18nDocsCount int) {
	for _, clean := range prodPaths {
		switch {
		case isI18nOrDocsPath(clean):
			i18nDocsCount++
		case isSecurityOrSchemaPath(clean):
			securityCount++
		}
	}
	return securityCount, i18nDocsCount
}

func isSecurityOrSchemaPath(clean string) bool {
	lower := strings.ToLower(clean)
	wrapped := "/" + lower + "/"
	if strings.Contains(wrapped, "/auth/") ||
		strings.Contains(wrapped, "/security/") ||
		strings.Contains(wrapped, "/hook/") ||
		strings.Contains(wrapped, "/sql/migrations/") {
		return true
	}
	return strings.Contains("/"+lower, "/routes/security") ||
		strings.Contains(lower, "acl_rules")
}

func isI18nOrDocsPath(clean string) bool {
	lower := strings.ToLower(clean)
	wrapped := "/" + lower + "/"
	if strings.Contains(wrapped, "/locales/") ||
		lower == "docs" ||
		strings.HasPrefix(lower, "docs/") {
		return true
	}
	base := strings.ToLower(path.Base(clean))
	return base == "localizable.xcstrings" ||
		base == "changelog.md" ||
		(strings.HasPrefix(base, "readme") && strings.HasSuffix(base, ".md"))
}

func formatConcernCandidates(
	containerCounts map[string]int,
	componentCounts map[string]int,
	multiContainer bool,
	multiComponent bool,
	securityCount int,
	i18nDocsCount int,
) []string {
	var candidates []string
	if multiContainer {
		for id, count := range containerCounts {
			candidates = append(candidates, fmt.Sprintf("container:%s (%d)", id, count))
		}
	}
	if multiComponent {
		for id, count := range componentCounts {
			candidates = append(candidates, fmt.Sprintf("component:%s (%d)", id, count))
		}
	}
	if securityCount > 0 {
		candidates = append(candidates, fmt.Sprintf("security/schema (%d)", securityCount))
	}
	if i18nDocsCount > 0 {
		candidates = append(candidates, fmt.Sprintf("i18n/docs (%d)", i18nDocsCount))
	}
	slices.Sort(candidates)
	return candidates
}

func formatConcernReasons(
	containerCount int,
	componentCount int,
	multiContainer bool,
	multiComponent bool,
	mixedLayers bool,
) []string {
	var reasons []string
	if multiContainer {
		reasons = append(reasons, fmt.Sprintf("C4-контейнеров: %d", containerCount))
	}
	if multiComponent {
		reasons = append(reasons, fmt.Sprintf("C4-компонентов: %d", componentCount))
	}
	if mixedLayers {
		reasons = append(reasons, "слои security/schema и i18n/docs")
	}
	return reasons
}
