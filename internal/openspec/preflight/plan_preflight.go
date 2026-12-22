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
	PreflightUnavailableCode          = "preflight_unavailable"
	PreflightIncompleteCode           = "preflight_incomplete"

	defaultMaxPreflightLineCountBytes int64 = 64 << 20 // 64 MiB safety cap
	lineCountReadChunkSize                  = 32 << 10 // 32 KiB streaming buffer
)

var maxPreflightLineCountBytes = defaultMaxPreflightLineCountBytes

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
	if err != nil {
		return []PlanPreflightWarning{{
			Code:    PreflightUnavailableCode,
			Path:    repoDir,
			Message: fmt.Sprintf("Предпроверка плана недоступна: каталог репозитория %s недоступен (%v)", repoDir, err),
		}}
	}
	if !info.IsDir() {
		return []PlanPreflightWarning{{
			Code:    PreflightUnavailableCode,
			Path:    repoDir,
			Message: fmt.Sprintf("Предпроверка плана недоступна: путь %s не является каталогом", repoDir),
		}}
	}
	if opts.ErosionWarnLines <= 0 {
		opts.ErosionWarnLines = erosion.DefaultPreflightErosionWarnLines
	}
	if opts.ErosionLimitLines <= 0 {
		opts.ErosionLimitLines = erosion.DefaultPreflightErosionLimitLines
	}

	idx := scanRepoTree(repoDir)
	var warnings []PlanPreflightWarning
	warnings = append(warnings, idx.walkWarnings()...)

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
			lines, ok, truncated, err := countFileLinesWithLimit(filepath.Join(repoDir, filepath.FromSlash(clean)), effectiveLineCountLimit())
			if err != nil {
				warnings = append(warnings, PlanPreflightWarning{
					Code:    PreflightIncompleteCode,
					Part:    part.Part,
					Path:    raw,
					Message: fmt.Sprintf("Проверка лимитов не завершена: не удалось прочитать файл %s (%v)", raw, err),
				})
				continue
			}
			if truncated && lines < opts.ErosionWarnLines {
				warnings = append(warnings, PlanPreflightWarning{
					Code:       PreflightIncompleteCode,
					Part:       part.Part,
					Path:       raw,
					LineCount:  lines,
					Message:    fmt.Sprintf("Проверка лимитов не завершена: файл %s превышает лимит чтения (%d байт), посчитано %d строк до усечения (порог %d)", raw, effectiveLineCountLimit(), lines, opts.ErosionWarnLines),
					Suggestion: "проверьте размер файла вручную или разбейте изменения на отдельный sibling-файл",
				})
				continue
			}
			if (!ok && !truncated) || lines < opts.ErosionWarnLines {
				continue
			}
			headroom := opts.ErosionLimitLines - lines
			msg := fmt.Sprintf("Проверка лимитов: файл %s содержит %d строк (потолок %d, запас %d) без нового sibling-файла — риск провала arch check -erosion", raw, lines, opts.ErosionLimitLines, headroom)
			if truncated {
				msg = fmt.Sprintf("Проверка лимитов: файл %s содержит не менее %d строк (превышен лимит чтения %d байт, потолок %d) без нового sibling-файла — риск провала arch check -erosion", raw, lines, effectiveLineCountLimit(), opts.ErosionLimitLines)
			}
			warnings = append(warnings, PlanPreflightWarning{
				Code:       "erosion_headroom_low",
				Part:       part.Part,
				Path:       raw,
				LineCount:  lines,
				Message:    msg,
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

func effectiveLineCountLimit() int64 {
	if maxPreflightLineCountBytes <= 0 {
		return defaultMaxPreflightLineCountBytes
	}
	return maxPreflightLineCountBytes
}

func countFileLinesFast(fullPath string) (int, bool) {
	lines, ok, _, _ := countFileLinesWithLimit(fullPath, effectiveLineCountLimit())
	return lines, ok
}

// countFileLinesWithLimit streams a file in fixed-size chunks up to maxBytes
// (requesting one extra byte to detect truncation). It returns ok=true only
// when the full non-empty, non-binary file was counted without truncation.
func countFileLinesWithLimit(fullPath string, maxBytes int64) (lines int, ok bool, truncated bool, err error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxPreflightLineCountBytes
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return 0, false, false, err
	}
	defer f.Close()

	buf := make([]byte, lineCountReadChunkSize)
	var total int64
	var lastByte byte
	for {
		remaining := maxBytes - total
		toRead := int64(len(buf))
		if remaining+1 < toRead {
			toRead = remaining + 1
		}
		n, readErr := f.Read(buf[:toRead])
		if n > 0 {
			chunk := buf[:n]
			if int64(n) > remaining {
				truncated = true
				chunk = buf[:remaining]
			}
			if len(chunk) > 0 {
				if bytes.IndexByte(chunk, 0) >= 0 {
					return 0, false, false, nil // binary file
				}
				lines += bytes.Count(chunk, []byte{'\n'})
				lastByte = chunk[len(chunk)-1]
				total += int64(len(chunk))
			}
			if truncated {
				if total > 0 && lastByte != '\n' {
					lines++
				}
				return lines, false, true, nil
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return 0, false, false, readErr
		}
	}
	if total == 0 {
		return 0, false, false, nil
	}
	if lastByte != '\n' {
		lines++
	}
	return lines, true, false, nil
}
