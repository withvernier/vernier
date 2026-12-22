package preflight

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"vernier/internal/langast"
	"vernier/internal/openspec/erosion"
)

const (
	DefaultPreflightErosionWarnLines  = erosion.DefaultPreflightErosionWarnLines
	DefaultPreflightErosionLimitLines = erosion.DefaultPreflightErosionLimitLines
	DirectoryMissingTrailingSlashCode = "directory_missing_trailing_slash"
)

type PlanPreflightOptions = erosion.PlanPreflightOptions

// PlanPreflightWarning describes a finding or an unavailable check on plan/proposal -path entries.
type PlanPreflightWarning struct {
	Code       string   `json:"code"`
	Part       string   `json:"part"`
	Path       string   `json:"path"`
	Message    string   `json:"message"`
	Suggestion string   `json:"suggestion,omitempty"`
	Candidates []string `json:"candidates,omitempty"`
	LineCount  int      `json:"line_count,omitempty"`
	FileCount  int      `json:"file_count,omitempty"`
	Overlaps   []string `json:"overlaps,omitempty"`
}

// PlanPreflightPart represents one plan part and its declared paths.
type PlanPreflightPart struct {
	Part  string
	Paths []string
}

// RunPlanPreflight runs deterministic static checks over plan/proposal paths:
// ghost_path_typo, erosion_headroom_low, missing_c4_manifest, missing code/API/contract dependencies,
// and part granularity (oversized_plan_part, mixed_part_concerns).
func RunPlanPreflight(repoDir string, parts []PlanPreflightPart, opts PlanPreflightOptions) []PlanPreflightWarning {
	repoDir = strings.TrimSpace(repoDir)
	if repoDir == "" || len(parts) == 0 {
		return nil
	}
	info, err := os.Stat(repoDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	if opts.ErosionWarnLines <= 0 {
		opts.ErosionWarnLines = erosion.DefaultPreflightErosionWarnLines
	}
	if opts.ErosionLimitLines <= 0 {
		opts.ErosionLimitLines = erosion.DefaultPreflightErosionLimitLines
	}

	idx := scanRepoTree(repoDir)
	var warnings []PlanPreflightWarning

	warnings = append(warnings, checkGhostPathTypos(idx, parts)...)
	warnings = append(warnings, checkSharedDirectoryReservations(idx, parts)...)
	warnings = append(warnings, checkErosionHeadroom(repoDir, idx, parts, opts)...)
	warnings = append(warnings, checkMissingC4Manifest(repoDir, idx, parts)...)
	warnings = append(warnings, checkMissingCodeDependencies(repoDir, idx, parts)...)
	warnings = append(warnings, checkPartGranularity(repoDir, parts)...)

	return warnings
}

func checkErosionHeadroom(repoDir string, idx *repoTreeIndex, parts []PlanPreflightPart, opts PlanPreflightOptions) []PlanPreflightWarning {
	var warnings []PlanPreflightWarning
	for _, part := range parts {
		newSiblingDirs := make(map[string]bool)
		var coveredDirs []string
		for _, raw := range part.Paths {
			clean, isDir := normalizePreflightPath(raw)
			if clean == "" {
				continue
			}
			if isDir {
				coveredDirs = append(coveredDirs, clean)
				continue
			}
			if _, exists := idx.files[clean]; !exists && langast.DetectByPath(clean) != langast.LangUnknown {
				newSiblingDirs[path.Dir(clean)] = true
			}
		}

		seen := make(map[string]bool, len(part.Paths))
		for _, raw := range part.Paths {
			clean, isDir := normalizePreflightPath(raw)
			if clean == "" || isDir || seen[clean] {
				continue
			}
			seen[clean] = true
			if _, exists := idx.files[clean]; !exists {
				continue
			}
			if langast.DetectByPath(clean) == langast.LangUnknown || isPreflightIntegrationTest(clean) {
				continue
			}
			dir := path.Dir(clean)
			if newSiblingDirs[dir] || dirCoveredByAny(dir, coveredDirs) {
				continue
			}
			lines, ok := countFileLinesFast(filepath.Join(repoDir, filepath.FromSlash(clean)))
			if !ok || lines < opts.ErosionWarnLines {
				continue
			}
			headroom := opts.ErosionLimitLines - lines
			warnings = append(warnings, PlanPreflightWarning{
				Code:       "erosion_headroom_low",
				Part:       part.Part,
				Path:       raw,
				LineCount:  lines,
				Message:    fmt.Sprintf("Проверка лимитов: файл %s содержит %d строк (потолок %d, запас %d) без нового sibling-файла — риск провала arch check -erosion", raw, lines, opts.ErosionLimitLines, headroom),
				Suggestion: fmt.Sprintf("добавьте новый sibling-файл в каталог %s/ в -path плана для вынесения новой логики", dir),
			})
		}
	}
	return warnings
}

func isPreflightIntegrationTest(file string) bool {
	if erosion.ClassifyScope(file) != "test" {
		return false
	}
	base := path.Base(file)
	if strings.HasSuffix(base, "IT.java") || strings.HasSuffix(base, "IT.kt") {
		return true
	}
	for _, part := range strings.Split(strings.ToLower(file), "/") {
		switch part {
		case "integration", "integrationtest", "integrationtests":
			return true
		}
	}
	name := strings.ToLower(base)
	return name == "integration_test.go" || strings.HasSuffix(name, "_integration_test.go") ||
		strings.Contains("."+name, ".integration.") || strings.HasSuffix(base, "IntegrationTest.java") || strings.HasSuffix(base, "IntegrationTest.kt")
}

func dirCoveredByAny(dir string, coveredDirs []string) bool {
	for _, cd := range coveredDirs {
		if dir == cd || strings.HasPrefix(dir, cd+"/") {
			return true
		}
	}
	return false
}

func countFileLinesFast(fullPath string) (int, bool) {
	f, err := os.Open(fullPath)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	const maxRead = 2 << 20 // 2 MiB safety cap
	data, err := io.ReadAll(io.LimitReader(f, maxRead))
	if err != nil || len(data) == 0 {
		return 0, false
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return 0, false // binary file
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n, true
}
