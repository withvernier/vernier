package preflight

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/langast"
	"vernier/internal/openspec/erosion"
)

const (
	DefaultPreflightErosionWarnLines  = erosion.DefaultPreflightErosionWarnLines
	DefaultPreflightErosionLimitLines = erosion.DefaultPreflightErosionLimitLines
	DirectoryMissingTrailingSlashCode = "directory_missing_trailing_slash"
	OverlyBroadDirectoryScopeCode     = "overly_broad_directory_scope"
	MissingPartDependencyCode         = "missing_part_dependency"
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

// PlanPreflightPart represents one plan part, its declared paths, and optional part dependencies.
type PlanPreflightPart struct {
	Part    string
	Paths   []string
	Depends []string
}

// RunPlanPreflight runs deterministic static checks over plan/proposal paths:
// ghost_path_typo, overly_broad_directory_scope, shared_directory_reservation,
// erosion_headroom_low, missing_c4_manifest, missing code/API/contract and cross-part dependencies,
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
	warnings = append(warnings, checkOverlyBroadDirectoryScopes(idx, parts)...)
	warnings = append(warnings, checkSharedDirectoryReservations(idx, parts)...)
	warnings = append(warnings, checkErosionHeadroom(repoDir, idx, parts, opts)...)
	warnings = append(warnings, checkMissingC4Manifest(repoDir, idx, parts)...)
	warnings = append(warnings, checkMissingCodeDependencies(repoDir, idx, parts)...)
	warnings = append(warnings, checkMissingPartDependencies(repoDir, idx, parts)...)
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

func detectSamePkgGoDepEdges(ctx *depAnalysisCtx, consumer, producer partDepInfo) []partDepEdge {
	var edges []partDepEdge
	for _, cf := range consumer.goAllFiles {
		if !strings.HasSuffix(cf, "_test.go") {
			continue
		}
		dir := path.Dir(cf)
		if !consumer.goProdDirs[dir] && producer.goProdDirs[dir] {
			edges = append(edges, partDepEdge{
				triggerPath: cf,
				target:      dir + "/",
				reason:      fmt.Sprintf("Go-тест зависит от продакшн-кода пакета %s из %s", dir, producer.key),
			})
		}
	}
	for _, cf := range consumer.goProdFiles {
		cDir := path.Dir(cf)
		if !producer.goProdDirs[cDir] {
			continue
		}
		cSum := ctx.parseGoFile(cf)
		if cSum == nil {
			continue
		}
		for _, pf := range producer.goProdFiles {
			if path.Dir(pf) != cDir || pf == cf {
				continue
			}
			if pSum := ctx.parseGoFile(pf); pSum != nil && goSummaryUsesDeclFrom(cSum, pSum) {
				edges = append(edges, partDepEdge{
					triggerPath: cf,
					target:      pf,
					reason:      fmt.Sprintf("использует символы из %s (%s)", pf, producer.key),
				})
			}
		}
	}
	return edges
}

func detectWebAndPipelineDepEdges(ctx *depAnalysisCtx, consumer, producer partDepInfo) []partDepEdge {
	var edges []partDepEdge
	if len(producer.tsProdFiles) > 0 || producer.firstOrvalPath != "" {
		for _, cf := range consumer.tsAllFiles {
			raw := ctx.readFileCapped(cf, maxDepFileReadBytes)
			if len(raw) == 0 {
				continue
			}
			for _, sub := range tsImportSpecRe.FindAllSubmatch(raw, -1) {
				if len(sub) < 2 {
					continue
				}
				spec := string(sub[1])
				if producer.firstOrvalPath != "" && consumer.firstOrvalPath == "" && strings.Contains(spec, "api/generated") {
					edges = append(edges, partDepEdge{
						triggerPath: cf,
						target:      producer.firstOrvalPath,
						reason:      fmt.Sprintf("импортирует Orval-клиент %s из %s", producer.firstOrvalPath, producer.key),
					})
				}
				for _, pf := range producer.tsProdFiles {
					if isDepTargetCovered(pf, consumer.planned) {
						continue
					}
					tNoExt := stripTSExt(pf)
					subNoExt := strings.TrimPrefix(tNoExt, "web/src/")
					isIdx := path.Base(tNoExt) == "index"
					if matchesWebModuleImport(cf, spec, tNoExt, subNoExt, path.Dir(tNoExt), path.Dir(subNoExt), isIdx) {
						edges = append(edges, partDepEdge{
							triggerPath: cf,
							target:      pf,
							reason:      fmt.Sprintf("импортирует TS-модуль %s из %s", pf, producer.key),
						})
					}
				}
			}
		}
	}
	if consumer.firstOrvalPath != "" && producer.firstOpenAPIPath != "" && consumer.firstOpenAPIPath == "" && producer.firstOrvalPath == "" {
		edges = append(edges, partDepEdge{
			triggerPath: consumer.firstOrvalPath,
			target:      producer.firstOpenAPIPath,
			reason:      fmt.Sprintf("генерируемый Orval-клиент зависит от %s из %s", producer.firstOpenAPIPath, producer.key),
		})
	}
	if consumer.firstDBG != "" && producer.firstSQLPath != "" && consumer.firstSQLPath == "" && producer.firstDBG == "" {
		edges = append(edges, partDepEdge{
			triggerPath: consumer.firstDBG,
			target:      producer.firstSQLPath,
			reason:      fmt.Sprintf("генерируемый dbgen зависит от SQL %s из %s", producer.firstSQLPath, producer.key),
		})
	}
	return edges
}

func parseGoFileImports(ctx *depAnalysisCtx, relPath string) []string {
	raw := ctx.readFileCapped(relPath, maxDepFileReadBytes)
	if len(raw) == 0 {
		return nil
	}
	file, err := parser.ParseFile(token.NewFileSet(), relPath, raw, parser.ImportsOnly)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(file.Imports))
	for _, imp := range file.Imports {
		if val, err := strconv.Unquote(imp.Path.Value); err == nil && val != "" {
			out = append(out, val)
		}
	}
	return out
}

func goSummaryUsesDeclFrom(consumer, producer *goFileSummary) bool {
	for _, st := range producer.structs {
		if st.hasFields && consumer.usedIdents[st.name] {
			return true
		}
	}
	for _, c := range producer.domainConsts {
		if consumer.usedIdents[c] {
			return true
		}
	}
	for _, fn := range producer.funcDecls {
		if consumer.calledFuncs[fn] {
			return true
		}
	}
	return false
}

func formatMissingPartDepWarning(consumerKey, producerKey string, edges []partDepEdge) PlanPreflightWarning {
	slices.SortFunc(edges, func(a, b partDepEdge) int {
		if c := strings.Compare(a.triggerPath, b.triggerPath); c != 0 {
			return c
		}
		if c := strings.Compare(a.target, b.target); c != 0 {
			return c
		}
		return strings.Compare(a.reason, b.reason)
	})
	var targets []string
	var reasons []string
	for _, e := range edges {
		if e.target != "" && !slices.Contains(targets, e.target) {
			targets = append(targets, e.target)
		}
		if e.reason != "" && !slices.Contains(reasons, e.reason) {
			reasons = append(reasons, e.reason)
		}
	}
	if len(targets) > maxDepCandidatesPerWarn {
		targets = targets[:maxDepCandidatesPerWarn]
	}
	return PlanPreflightWarning{
		Code:       MissingPartDependencyCode,
		Part:       consumerKey,
		Path:       edges[0].triggerPath,
		Overlaps:   []string{producerKey},
		Candidates: targets,
		Message:    fmt.Sprintf("Проверка зависимостей частей: часть %s (%s) зависит от %s (%s), но не объявляет -depends %s", consumerKey, edges[0].triggerPath, producerKey, strings.Join(reasons, "; "), producerKey),
		Suggestion: fmt.Sprintf("добавьте -depends %s к части %s, чтобы Координатор выполнял её после готовности %s", producerKey, consumerKey, producerKey),
	}
}
