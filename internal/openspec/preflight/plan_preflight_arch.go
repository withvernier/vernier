package preflight

import (
	"fmt"
	"path"
	"strings"

	"vernier/internal/openspec/core"
)

func checkMissingC4Manifest(repoDir string, idx *repoTreeIndex, parts []PlanPreflightPart) []PlanPreflightWarning {
	arch, err := core.LoadArchitecture(repoDir)
	if err != nil || len(arch.Components) == 0 {
		return nil
	}
	coversManifest := planCoversManifest(parts)
	coversADR := planCoversADR(parts)

	var warnings []PlanPreflightWarning
	for _, part := range parts {
		reportedNewDir := make(map[string]bool)
		for _, raw := range part.Paths {
			clean, isDir := normalizePreflightPath(raw)
			if clean == "" {
				continue
			}
			dir := clean
			if !isDir {
				dir = path.Dir(clean)
			}
			if dir == "." || dir == "" || reportedNewDir[dir] || isNonC4PreflightDir(dir) {
				continue
			}
			if _, exists := idx.dirs[dir]; exists {
				continue
			}
			if len(core.ResolvePathHints(arch, []string{clean})) == 0 {
				reportedNewDir[dir] = true
				if !coversManifest {
					warnings = append(warnings, PlanPreflightWarning{
						Code:       "missing_c4_manifest",
						Part:       part.Part,
						Path:       raw,
						Message:    fmt.Sprintf("Проверка C4: новый каталог %s/ не принадлежит ни одному C4-компоненту, а openspec/architecture.yaml отсутствует в -path — риск провала arch check -reflexion -strict", dir),
						Suggestion: "добавьте openspec/architecture.yaml в -path плана и обновите карту C4",
					})
				} else if !coversADR {
					warnings = append(warnings, PlanPreflightWarning{
						Code:       "missing_adr_for_c4",
						Part:       part.Part,
						Path:       raw,
						Message:    fmt.Sprintf("Проверка ADR-медиации: новый каталог %s/ и openspec/architecture.yaml в плане без пути в docs/adr/ — новый C4-компонент без активного ADR не пройдёт arch check -reflexion -strict", dir),
						Suggestion: "добавьте docs/adr/ADR-NNNN-*.md в -path плана и укажите новый компонент в affects_c4 активного ADR",
					})
				}
			}
		}

	}
	return warnings
}

func planCoversManifest(parts []PlanPreflightPart) bool {
	for _, part := range parts {
		for _, raw := range part.Paths {
			clean, isDir := normalizePreflightPath(raw)
			if clean == core.ManifestPath || (isDir && (clean == "openspec" || strings.HasPrefix(core.ManifestPath, clean+"/"))) {
				return true
			}
		}
	}
	return false
}

func planCoversADR(parts []PlanPreflightPart) bool {
	for _, part := range parts {
		for _, raw := range part.Paths {
			clean, isDir := normalizePreflightPath(raw)
			if clean == "docs/adr" || strings.HasPrefix(clean, "docs/adr/") || (isDir && clean == "docs") {
				return true
			}
		}
	}
	return false
}

func isNonC4PreflightDir(dir string) bool {
	first, _, _ := strings.Cut(dir, "/")
	if strings.HasPrefix(first, ".") {
		return true
	}
	switch strings.ToLower(first) {
	case "docs", "openspec", "scripts", "testdata", "tmp":
		return true
	default:
		return false
	}
}
