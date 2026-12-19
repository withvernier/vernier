package openspec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"vernier/internal/langast"
)

const (
	DefaultPreflightErosionWarnLines  = 520
	DefaultPreflightErosionLimitLines = DefaultMaxFileLines
)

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

// PlanPreflightOptions configures deterministic preflight thresholds.
type PlanPreflightOptions struct {
	ErosionWarnLines  int
	ErosionLimitLines int
}

// RunPlanPreflight runs deterministic static checks over plan/proposal paths:
// ghost_path_typo, erosion_headroom_low, missing_c4_manifest, and missing code/API/contract dependencies.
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
		opts.ErosionWarnLines = DefaultPreflightErosionWarnLines
	}
	if opts.ErosionLimitLines <= 0 {
		opts.ErosionLimitLines = DefaultPreflightErosionLimitLines
	}

	idx := scanRepoTree(repoDir)
	var warnings []PlanPreflightWarning

	warnings = append(warnings, checkGhostPathTypos(idx, parts)...)
	warnings = append(warnings, checkErosionHeadroom(repoDir, idx, parts, opts)...)
	warnings = append(warnings, checkMissingC4Manifest(repoDir, idx, parts)...)
	warnings = append(warnings, checkMissingCodeDependencies(repoDir, idx, parts)...)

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
	if classifyErosionScope(file) != "test" {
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

func buildDerivedContractDeps(ctx *depAnalysisCtx, touchedSchemas []affectedOpenAPISchema) []depReason {
	label := "Huma API-маршрутов"
	if len(touchedSchemas) > 0 {
		names := make([]string, 0, min(len(touchedSchemas), 3))
		for i := 0; i < len(touchedSchemas) && i < 3; i++ {
			names = append(names, touchedSchemas[i].name)
		}
		label = "OpenAPI-схемы " + strings.Join(names, ", ")
	}
	var deps []depReason
	if ctx.hasFile(openAPISpecPath) {
		deps = append(deps, depReason{target: openAPISpecPath, reason: "производная OpenAPI-спецификация для " + label})
	}
	if ctx.hasDir(orvalGeneratedDir) {
		deps = append(deps, depReason{target: orvalGeneratedDirPath, reason: "производный Orval-клиент и модели для " + label})
	}
	return deps
}

func analyzeOpenAPIPlanDependencies(ctx *depAnalysisCtx, clean string, isDir bool) []depReason {
	var deps []depReason
	hasOpenAPI, hasOrval := ctx.hasFile(openAPISpecPath), ctx.hasDir(orvalGeneratedDir)
	isOrvalPath := clean == orvalGeneratedDir || strings.HasPrefix(clean, orvalGeneratedDirPath)
	isSpecTrigger := clean == openAPISpecPath || clean == openAPIGenScriptPath || clean == orvalConfigPath

	if isSpecTrigger && hasOrval {
		deps = append(deps, depReason{target: orvalGeneratedDirPath, reason: "производные файлы Orval генерируются из " + clean})
	} else if isOrvalPath && hasOpenAPI {
		deps = append(deps, depReason{target: openAPISpecPath, reason: "исходная OpenAPI-спецификация для Orval-кодогенерации"})
	}

	if !isDir && strings.HasPrefix(clean, orvalGeneratedDir+"/model/") && strings.HasSuffix(clean, ".ts") {
		if sc, ok := parseOrvalModelSchema(ctx.readFileCapped(clean, maxDepFileReadBytes), clean); ok {
			deps = append(deps, findWebTestFixtureDeps(ctx, []affectedOpenAPISchema{sc})...)
		}
	}
	if hasOpenAPI && (isSpecTrigger || isOrvalPath) {
		drifted := findDriftedOpenAPISchemas(ctx)
		for _, d := range drifted {
			if d.sourceFile != "" {
				deps = append(deps, depReason{
					target: d.sourceFile,
					reason: fmt.Sprintf("Go-тип %s содержит несинхронизированные обязательные поля (%s)", d.name, strings.Join(d.unsyncedFields, ", ")),
				})
			}
		}
		deps = append(deps, findWebTestFixtureDeps(ctx, drifted)...)
	}
	return deps
}

func findDriftedOpenAPISchemas(ctx *depAnalysisCtx) []affectedOpenAPISchema {
	schemas := ctx.getOpenAPISchemas()
	if len(schemas) == 0 {
		return nil
	}
	humaDirs := make(map[string]bool)
	for _, f := range ctx.idx.allFiles {
		if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") || isGeneratedGoPath(f) || humaDirs[path.Dir(f)] {
			continue
		}
		if raw := ctx.readFileCapped(f, maxDepFileReadBytes); bytes.Contains(raw, []byte("huma.Register")) || bytes.Contains(raw, []byte("OpenAPISpecJSON")) {
			humaDirs[path.Dir(f)] = true
		}
	}
	var drifted []affectedOpenAPISchema
	seen := make(map[string]bool)
	for dir := range humaDirs {
		for _, f := range ctx.idx.dirFiles[dir] {
			if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") || !bytes.Contains(ctx.readFileCapped(f, maxDepFileReadBytes), []byte(`json:"`)) {
				continue
			}
			parsed := ctx.parseGoFile(f)
			if parsed == nil {
				continue
			}
			for _, st := range parsed.structs {
				schemaName := toOpenAPISchemaName(st.name)
				spec, ok := schemas[schemaName]
				if len(st.requiredJSONFields) == 0 || !ok || seen[schemaName] || !sharesSchemaProperties(st.jsonFields, spec.properties) {
					continue
				}
				var unsynced []string
				for _, rf := range st.requiredJSONFields {
					if !spec.required[rf] {
						unsynced = append(unsynced, rf)
					}
				}
				if len(unsynced) > 0 {
					seen[schemaName] = true
					drifted = append(drifted, affectedOpenAPISchema{
						name: schemaName, requiredFields: spec.reqList, unsyncedFields: unsynced, sourceFile: f,
					})
				}
			}
		}
	}
	slices.SortFunc(drifted, func(a, b affectedOpenAPISchema) int { return strings.Compare(a.name, b.name) })
	return drifted
}

func findWebTestFixtureDeps(ctx *depAnalysisCtx, schemas []affectedOpenAPISchema) []depReason {
	testFiles := ctx.getWebTestFiles()
	if len(testFiles) == 0 || len(schemas) == 0 {
		return nil
	}
	var deps []depReason
	for _, sc := range schemas {
		var matches []string
		for _, tf := range testFiles {
			raw := ctx.readFileCapped(tf, maxDepFileReadBytes)
			if len(raw) == 0 || ((len(sc.name) < 8 || !hasWordBytes(raw, []byte(sc.name))) && !matchesRequiredFieldFixture(raw, sc.requiredFields)) {
				continue
			}
			if len(sc.unsyncedFields) > 0 && hasAllObjectKeys(raw, sc.unsyncedFields) {
				continue
			}
			matches = append(matches, tf)
		}
		if len(matches) == 0 || len(matches) > maxWebTestFixtureFanout {
			continue
		}
		reason := fmt.Sprintf("тестовая фикстура зависит от схемы %s и её обязательных полей", sc.name)
		if len(sc.unsyncedFields) > 0 {
			reason = fmt.Sprintf("тестовая фикстура %s не содержит новых обязательных полей (%s) из %s", sc.name, strings.Join(sc.unsyncedFields, ", "), sc.sourceFile)
		}
		for _, tf := range matches {
			deps = append(deps, depReason{target: tf, reason: reason})
		}
	}
	return deps
}

func (ctx *depAnalysisCtx) getOpenAPISchemas() map[string]openAPISchemaInfo {
	if ctx.openAPILoaded {
		return ctx.openAPISchema
	}
	ctx.openAPILoaded = true
	if !ctx.hasFile(openAPISpecPath) {
		return nil
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
				Required   []string                   `json:"required"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if raw := ctx.readFileCapped(openAPISpecPath, maxOpenAPIReadBytes); len(raw) == 0 || json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	out := make(map[string]openAPISchemaInfo, len(doc.Components.Schemas))
	for name, sc := range doc.Components.Schemas {
		props, req := make(map[string]bool, len(sc.Properties)), make(map[string]bool, len(sc.Required))
		for k := range sc.Properties {
			props[k] = true
		}
		for _, k := range sc.Required {
			req[k] = true
		}
		out[name] = openAPISchemaInfo{properties: props, required: req, reqList: sc.Required}
	}
	ctx.openAPISchema = out
	return out
}

func (ctx *depAnalysisCtx) getWebTestFiles() []string {
	if ctx.webTestsReady {
		return ctx.webTestFiles
	}
	ctx.webTestsReady = true
	for _, f := range ctx.idx.allFiles {
		if len(ctx.webTestFiles) >= maxWebTestFilesToScan {
			break
		}
		if isWebTestOrFixturePath(f) {
			ctx.webTestFiles = append(ctx.webTestFiles, f)
		}
	}
	return ctx.webTestFiles
}

func buildSiblingSearchTokens(ctx *depAnalysisCtx, dir string, src *goFileSummary) [][]byte {
	seen := make(map[string]bool)
	var out [][]byte
	addIfNarrow := func(s string, maxHits int) {
		if len(s) >= 4 && !seen[s] && countDirTokenHits(ctx, dir, []byte(s), false, maxHits+1) <= maxHits {
			seen[s] = true
			out = append(out, []byte(s))
		}
	}
	for _, st := range src.structs {
		if st.hasFields {
			addIfNarrow(st.name, maxSiblingStructFanout+2)
		}
	}
	for _, ut := range src.usedTypes {
		addIfNarrow(ut, maxSiblingStructFanout+2)
	}
	for _, c := range src.domainConsts {
		addIfNarrow(c, maxSiblingConstFanout+1)
	}
	return out
}

func countDirTokenHits(ctx *depAnalysisCtx, dir string, tokenBytes []byte, includeTests bool, limit int) int {
	hits := 0
	for _, f := range ctx.idx.dirFiles[dir] {
		if strings.HasSuffix(f, ".go") && (includeTests || !strings.HasSuffix(f, "_test.go")) && bytes.Contains(ctx.readFileCapped(f, maxDepFileReadBytes), tokenBytes) {
			if hits++; limit > 0 && hits >= limit {
				return hits
			}
		}
	}
	return hits
}

func parseOrvalModelSchema(raw []byte, relPath string) (affectedOpenAPISchema, bool) {
	schemaName, inInterface := "", false
	var reqFields []string
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(t, "export interface "); ok {
			if idx := strings.IndexAny(rest, " {"); idx > 0 {
				schemaName, inInterface = rest[:idx], true
			}
		} else if inInterface && strings.HasPrefix(t, "}") {
			break
		} else if inInterface {
			if key, _, ok := strings.Cut(t, ":"); ok {
				if key = strings.Trim(strings.TrimSpace(key), `"'`); key != "" && !strings.HasSuffix(key, "?") && !strings.ContainsAny(key, " /") {
					reqFields = append(reqFields, key)
				}
			}
		}
	}
	return affectedOpenAPISchema{name: schemaName, requiredFields: reqFields, sourceFile: relPath}, schemaName != ""
}

func matchesRequiredFieldFixture(data []byte, reqFields []string) bool {
	if len(reqFields) < 4 {
		return false
	}
	matched, specific := 0, 0
	for _, key := range reqFields {
		if hasObjectKey(data, key) {
			matched++
			if strings.Contains(key, "_") || len(key) >= 7 {
				specific++
			}
		}
	}
	return matched >= min(len(reqFields), 5) && matched*100/len(reqFields) >= 60 && specific >= 2
}

func hasAllObjectKeys(data []byte, keys []string) bool {
	return len(keys) > 0 && !slices.ContainsFunc(keys, func(k string) bool { return !hasObjectKey(data, k) })
}

func hasObjectKey(data []byte, key string) bool {
	if key == "" {
		return false
	}
	needle := []byte(key + ":")
	for off := 0; off < len(data); {
		idx := bytes.Index(data[off:], needle)
		if idx < 0 {
			break
		}
		if pos := off + idx; pos == 0 || !isIdentByte(data[pos-1]) {
			return true
		} else {
			off = pos + len(needle)
		}
	}
	return bytes.Contains(data, []byte(`"`+key+`":`))
}

func hasWordBytes(data, needle []byte) bool {
	for off := 0; off < len(data); {
		idx := bytes.Index(data[off:], needle)
		if idx < 0 {
			return false
		}
		start, end := off+idx, off+idx+len(needle)
		if (start == 0 || !isIdentByte(data[start-1])) && (end == len(data) || !isIdentByte(data[end])) {
			return true
		}
		off = end
	}
	return false
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func bytesContainsAny(data []byte, tokens [][]byte) bool {
	return slices.ContainsFunc(tokens, func(tok []byte) bool { return bytes.Contains(data, tok) })
}

func bytesContainsSchemaKey(data []byte, schemaName string) bool {
	return schemaName != "" && bytes.Contains(data, []byte(`"`+schemaName+`":`))
}

func normalizePlannedPaths(paths []string) []normalizedPlannedPath {
	out := make([]normalizedPlannedPath, 0, len(paths))
	for _, raw := range paths {
		if clean, isDir := normalizePreflightPath(raw); clean != "" {
			out = append(out, normalizedPlannedPath{clean: clean, lower: strings.ToLower(clean), isDir: isDir})
		}
	}
	return out
}

func isDepTargetCovered(target string, planned []normalizedPlannedPath) bool {
	tIsDir, tLower := strings.HasSuffix(target, "/"), strings.ToLower(strings.TrimSuffix(target, "/"))
	return slices.ContainsFunc(planned, func(p normalizedPlannedPath) bool {
		return (p.lower == tLower && (!tIsDir || p.isDir)) || (p.isDir && strings.HasPrefix(tLower, p.lower+"/"))
	})
}

func filterUncoveredDeps(deps []depReason, planned []normalizedPlannedPath, seenInPart map[string]bool) []depReason {
	byTarget := make(map[string][]string)
	for _, d := range deps {
		if d.target == "" || isDepTargetCovered(d.target, planned) || seenInPart[strings.ToLower(d.target)] {
			continue
		}
		if !slices.Contains(byTarget[d.target], d.reason) {
			byTarget[d.target] = append(byTarget[d.target], d.reason)
		}
	}
	if len(byTarget) == 0 {
		return nil
	}
	targets := make([]string, 0, len(byTarget))
	for t := range byTarget {
		targets = append(targets, t)
	}
	slices.Sort(targets)
	if len(targets) > maxDepCandidatesPerWarn {
		targets = targets[:maxDepCandidatesPerWarn]
	}
	out := make([]depReason, 0, len(targets))
	for _, t := range targets {
		slices.Sort(byTarget[t])
		out = append(out, depReason{target: t, reason: strings.Join(byTarget[t], "; ")})
	}
	return out
}

func isOpenAPIOrOrvalPath(clean string, isDir bool) bool {
	return clean == openAPISpecPath || clean == openAPIGenScriptPath || clean == orvalConfigPath ||
		clean == orvalGeneratedDir || strings.HasPrefix(clean, orvalGeneratedDirPath) || (isDir && clean == "web/src/api")
}

func isWebTestOrFixturePath(rel string) bool {
	lower := strings.ToLower(rel)
	if strings.HasPrefix(rel, orvalGeneratedDirPath) || (!strings.HasSuffix(lower, ".ts") && !strings.HasSuffix(lower, ".tsx")) {
		return false
	}
	base := path.Base(lower)
	return strings.HasPrefix(lower, "web/test/") || strings.Contains(lower, "/test/") || strings.Contains(lower, "/__tests__/") ||
		strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") || strings.Contains(base, "fixture") || strings.Contains(base, "mock")
}

func isGeneratedGoPath(rel string) bool {
	return strings.Contains(rel, "/dbgen/") || strings.HasSuffix(rel, ".pb.go") || strings.HasSuffix(rel, "_gen.go")
}

func isAPISiblingFile(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	return strings.HasPrefix(base, "api_") || strings.Contains(base, "handler") || strings.Contains(base, "route")
}

func isDomainCodeConst(name string) bool {
	return len(name) >= 8 && slices.ContainsFunc([]string{"Code", "Mode", "Status", "Kind", "Key", "Prefix", "Header", "Event", "Action"}, func(s string) bool {
		return strings.HasSuffix(name, s)
	})
}

func toOpenAPISchemaName(goType string) string {
	if goType == "" {
		return ""
	}
	runes := []rune(goType)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func sharesSchemaProperties(goFields []string, specProps map[string]bool) bool {
	shared := 0
	for _, f := range goFields {
		if specProps[f] {
			shared++
		}
	}
	return len(specProps) > 0 && shared >= min(2, len(specProps))
}

func isGoBuiltinIdent(name string) bool {
	switch name {
	case "any", "bool", "byte", "comparable", "complex64", "complex128", "error", "float32", "float64",
		"int", "int8", "int16", "int32", "int64", "rune", "string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr":
		return true
	default:
		return false
	}
}
