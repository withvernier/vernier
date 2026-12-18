package openspec

import (
	"fmt"
	"path"
	"strings"
)

func checkMissingC4Manifest(repoDir string, idx *repoTreeIndex, parts []PlanPreflightPart) []PlanPreflightWarning {
	arch, err := LoadArchitecture(repoDir)
	if err != nil || len(arch.Components) == 0 {
		return nil
	}
	if planCoversManifest(parts) {
		return nil
	}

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
			if len(ResolvePathHints(arch, []string{clean})) == 0 {
				reportedNewDir[dir] = true
				warnings = append(warnings, PlanPreflightWarning{
					Code:       "missing_c4_manifest",
					Part:       part.Part,
					Path:       raw,
					Message:    fmt.Sprintf("Проверка C4: новый каталог %s/ не принадлежит ни одному C4-компоненту, а openspec/architecture.yaml отсутствует в -path — риск провала arch check -reflexion -strict", dir),
					Suggestion: "добавьте openspec/architecture.yaml в -path плана и обновите карту C4",
				})
			}
		}

	}
	return warnings
}

func planCoversManifest(parts []PlanPreflightPart) bool {
	for _, part := range parts {
		for _, raw := range part.Paths {
			clean, isDir := normalizePreflightPath(raw)
			if clean == manifest || (isDir && (clean == "openspec" || strings.HasPrefix(manifest, clean+"/"))) {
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
