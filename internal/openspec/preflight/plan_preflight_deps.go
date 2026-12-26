package preflight

import (
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
)

const (
	openAPISpecPath       = "web/openapi.json"
	orvalGeneratedDir     = "web/src/api/generated"
	orvalGeneratedDirPath = "web/src/api/generated/"
	openAPIGenScriptPath  = "scripts/gen_openapi.go"
	orvalConfigPath       = "web/orval.config.ts"

	maxDepFileReadBytes      = 512 << 10
	maxOpenAPIReadBytes      = 8 << 20
	maxSiblingStructFanout   = 6
	maxSiblingConstFanout    = 4
	maxCrossPkgStructFanout  = 5
	maxWebTestFixtureFanout  = 10
	maxDepCandidatesPerWarn  = 12
	maxCrossPkgGoFilesToScan = 800
	maxWebTestFilesToScan    = 500
)

type depReason struct{ target, reason string }

type normalizedPlannedPath struct {
	clean, lower string
	isDir        bool
}

type openAPISchemaInfo struct {
	properties, required map[string]bool
	reqList              []string
}

type affectedOpenAPISchema struct {
	name, sourceFile               string
	requiredFields, unsyncedFields []string
}

type depAnalysisCtx struct {
	repoDir       string
	idx           *repoTreeIndex
	goCache       map[string]*goFileSummary
	fileBytes     map[string][]byte
	openAPILoaded bool
	openAPISchema map[string]openAPISchemaInfo
	webTestFiles  []string
	webTestsReady bool
}

// DetectPlanDependencyWarnings runs static Go type, API handler, OpenAPI/Orval,
// and test-fixture dependency diagnostics for the given plan parts.
func DetectPlanDependencyWarnings(repoDir string, parts []PlanPreflightPart) []PlanPreflightWarning {
	repoDir = strings.TrimSpace(repoDir)
	if repoDir == "" || len(parts) == 0 {
		return nil
	}
	info, err := os.Stat(repoDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	return checkMissingCodeDependencies(repoDir, scanRepoTree(repoDir), parts)
}

func checkMissingCodeDependencies(repoDir string, idx *repoTreeIndex, parts []PlanPreflightPart) []PlanPreflightWarning {
	if idx == nil || len(parts) == 0 {
		return nil
	}
	ctx := &depAnalysisCtx{
		repoDir:   repoDir,
		idx:       idx,
		goCache:   make(map[string]*goFileSummary),
		fileBytes: make(map[string][]byte),
	}
	var warnings []PlanPreflightWarning
	for _, part := range parts {
		warnings = append(warnings, analyzePartCodeDependencies(ctx, part)...)
	}
	return warnings
}

func analyzePartCodeDependencies(ctx *depAnalysisCtx, part PlanPreflightPart) []PlanPreflightWarning {
	planned := normalizePlannedPaths(part.Paths)
	if len(planned) == 0 {
		return nil
	}
	var warnings []PlanPreflightWarning
	seenSource := make(map[string]bool, len(part.Paths))
	seenTargets := make(map[string]bool)

	for _, raw := range part.Paths {
		clean, isDir := normalizePreflightPath(raw)
		if clean == "" || seenSource[raw] {
			continue
		}
		seenSource[raw] = true

		var deps []depReason
		if !isDir && strings.HasSuffix(clean, ".go") && !strings.HasSuffix(clean, "_test.go") && ctx.hasFile(clean) {
			deps = append(deps, analyzeGoFileDependencies(ctx, clean)...)
		}
		if isOpenAPIOrOrvalPath(clean, isDir) {
			deps = append(deps, analyzeOpenAPIPlanDependencies(ctx, clean, isDir)...)
		}
		deps = append(deps, analyzeExtendedPlanDependencies(ctx, clean, isDir, planned)...)

		filtered := filterUncoveredDeps(deps, planned, seenTargets)
		if len(filtered) == 0 {
			continue
		}
		candidates := make([]string, 0, len(filtered))
		details := make([]string, 0, len(filtered))
		for _, d := range filtered {
			seenTargets[strings.ToLower(d.target)] = true
			candidates = append(candidates, d.target)
			details = append(details, fmt.Sprintf("%s (%s)", d.target, d.reason))
		}
		warnings = append(warnings, PlanPreflightWarning{
			Code:       "missing_coupled_paths",
			Part:       part.Part,
			Path:       raw,
			Candidates: candidates,
			Message:    fmt.Sprintf("Проверка зависимостей: изменения в %s затрагивают связанные файлы вне -path: %s", raw, strings.Join(details, "; ")),
			Suggestion: fmt.Sprintf("проверьте и при необходимости добавьте в -path: %s", strings.Join(candidates, ", ")),
		})
	}
	return warnings
}

func analyzeGoFileDependencies(ctx *depAnalysisCtx, relPath string) []depReason {
	src := ctx.parseGoFile(relPath)
	if src == nil {
		return nil
	}
	var deps []depReason
	var touchedSchemas []affectedOpenAPISchema
	seenSchema := make(map[string]bool)
	addSchema := func(sc affectedOpenAPISchema) {
		if sc.name == "" || seenSchema[sc.name] {
			return
		}
		seenSchema[sc.name] = true
		touchedSchemas = append(touchedSchemas, sc)
	}

	siblingDeps, siblingSchemas := collectSiblingGoDependencies(ctx, src)
	deps = append(deps, siblingDeps...)
	for _, sc := range siblingSchemas {
		addSchema(sc)
	}
	deps = append(deps, collectCrossPkgStructDependencies(ctx, src)...)

	var jsonStructs []goStructDecl
	for _, st := range src.structs {
		if len(st.jsonFields) > 0 {
			jsonStructs = append(jsonStructs, st)
		}
	}
	if len(jsonStructs) > 0 {
		openAPIRaw := ctx.readFileCapped(openAPISpecPath, maxOpenAPIReadBytes)
		var openAPISchemas map[string]openAPISchemaInfo
		for _, st := range jsonStructs {
			schemaName := toOpenAPISchemaName(st.name)
			inSpec := false
			if len(openAPIRaw) > 0 && bytesContainsSchemaKey(openAPIRaw, schemaName) {
				if openAPISchemas == nil {
					openAPISchemas = ctx.getOpenAPISchemas()
				}
				_, inSpec = openAPISchemas[schemaName]
			}
			if inSpec || src.humaBodies[st.name] {
				addSchema(affectedOpenAPISchema{name: schemaName, requiredFields: st.requiredJSONFields, sourceFile: relPath})
			}
		}
	}

	if len(touchedSchemas) > 0 || src.registersH {
		deps = append(deps, buildDerivedContractDeps(ctx, touchedSchemas)...)
	}
	if len(touchedSchemas) > 0 {
		deps = append(deps, findWebTestFixtureDeps(ctx, touchedSchemas)...)
	}
	return deps
}

type siblingScanResult struct {
	directDeps  []depReason
	humaSchemas []affectedOpenAPISchema
	structUsers map[string][]*goFileSummary
	structTests map[string][]*goFileSummary
	constUsers  map[string][]*goFileSummary
}

func collectSiblingGoDependencies(ctx *depAnalysisCtx, src *goFileSummary) ([]depReason, []affectedOpenAPISchema) {
	scan := scanSiblingGoFiles(ctx, src)
	if scan == nil {
		return nil, nil
	}
	deps := scan.directDeps
	humaSchemas := scan.humaSchemas

	for _, st := range src.structs {
		if users := scan.structUsers[st.name]; len(users) > 0 && len(users) <= maxSiblingStructFanout {
			for _, sib := range users {
				if sib.registersAPI || sib.humaBodies[st.name] {
					deps = append(deps, depReason{target: sib.relPath, reason: fmt.Sprintf("API-обработчик использует Go-тип %s", st.name)})
					if sib.registersH || sib.humaBodies[st.name] {
						humaSchemas = append(humaSchemas, affectedOpenAPISchema{
							name: toOpenAPISchemaName(st.name), requiredFields: st.requiredJSONFields, sourceFile: src.relPath,
						})
					}
				} else if len(st.jsonFields) > 0 {
					deps = append(deps, depReason{target: sib.relPath, reason: fmt.Sprintf("использует связанный Go-тип %s", st.name)})
				}
			}
		}
		if tUsers := scan.structTests[st.name]; len(st.jsonFields) > 0 && len(tUsers) > 0 && len(tUsers) <= maxSiblingStructFanout {
			for _, sib := range tUsers {
				deps = append(deps, depReason{target: sib.relPath, reason: fmt.Sprintf("Go-тест зависит от Go-типа %s", st.name)})
			}
		}
	}

	for _, cName := range src.domainConsts {
		if users := scan.constUsers[cName]; len(users) > 0 && len(users) <= maxSiblingConstFanout {
			for _, sib := range users {
				deps = append(deps, depReason{target: sib.relPath, reason: fmt.Sprintf("зависит от константы %s", cName)})
			}
		}
	}
	return deps, humaSchemas
}

func scanSiblingGoFiles(ctx *depAnalysisCtx, src *goFileSummary) *siblingScanResult {
	dir := path.Dir(src.relPath)
	siblings := ctx.idx.dirFiles[dir]
	tokens := buildSiblingSearchTokens(ctx, dir, src)
	if len(siblings) <= 1 || (len(tokens) == 0 && len(src.funcDecls) == 0) {
		return nil
	}
	res := &siblingScanResult{
		structUsers: make(map[string][]*goFileSummary),
		structTests: make(map[string][]*goFileSummary),
		constUsers:  make(map[string][]*goFileSummary),
	}

	var funcTokens [][]byte
	for _, fn := range src.funcDecls {
		funcTokens = append(funcTokens, []byte(fn))
	}
	for _, sibPath := range siblings {
		if sibPath == src.relPath || !strings.HasSuffix(sibPath, ".go") {
			continue
		}
		isAPICand := !strings.HasSuffix(sibPath, "_test.go") && isAPISiblingFile(sibPath) && len(funcTokens) > 0
		if len(tokens) == 0 && !isAPICand {
			continue
		}
		raw := ctx.readFileCapped(sibPath, maxDepFileReadBytes)
		if len(raw) == 0 || (!bytesContainsAny(raw, tokens) && !(isAPICand && bytesContainsAny(raw, funcTokens))) {
			continue
		}
		sib := ctx.parseGoFile(sibPath)
		if sib == nil {
			continue
		}
		isTest := strings.HasSuffix(sibPath, "_test.go")
		if !isTest {
			recordSiblingDirectDeps(ctx, dir, src, sib, res)
		}
		for _, st := range src.structs {
			if !st.hasFields || !sib.usedIdents[st.name] {
				continue
			}
			if isTest {
				res.structTests[st.name] = append(res.structTests[st.name], sib)
			} else {
				res.structUsers[st.name] = append(res.structUsers[st.name], sib)
			}
		}
		if !isTest {
			for _, cName := range src.domainConsts {
				if sib.usedIdents[cName] {
					res.constUsers[cName] = append(res.constUsers[cName], sib)
				}
			}
		}
	}
	return res
}

func recordSiblingDirectDeps(ctx *depAnalysisCtx, dir string, src, sib *goFileSummary, res *siblingScanResult) {
	for _, usedType := range src.usedTypes {
		st, ok := sib.structByName[usedType]
		if !ok || !st.hasFields || len(st.jsonFields) == 0 {
			continue
		}
		if countDirTokenHits(ctx, dir, []byte(usedType), false, maxSiblingStructFanout+3) > maxSiblingStructFanout+2 {
			continue
		}
		reason := fmt.Sprintf("объявляет используемый Go-тип %s", st.name)
		if sib.registersAPI || sib.humaBodies[st.name] {
			reason = fmt.Sprintf("объявляет используемый API-тип %s и обработчик", st.name)
		}
		res.directDeps = append(res.directDeps, depReason{target: sib.relPath, reason: reason})
		if sib.registersH || sib.humaBodies[st.name] {
			res.humaSchemas = append(res.humaSchemas, affectedOpenAPISchema{
				name: toOpenAPISchemaName(st.name), requiredFields: st.requiredJSONFields, sourceFile: sib.relPath,
			})
		}
	}
	if sib.registersAPI {
		for _, fn := range src.funcDecls {
			if sib.calledFuncs[fn] {
				res.directDeps = append(res.directDeps, depReason{
					target: sib.relPath, reason: fmt.Sprintf("API-обработчик вызывает %s", fn),
				})
			}
		}
	}
}

func collectCrossPkgStructDependencies(ctx *depAnalysisCtx, src *goFileSummary) []depReason {
	if src.pkgName == "" || src.pkgName == "main" {
		return nil
	}
	var exportedJSON []goStructDecl
	for _, st := range src.structs {
		if st.exported && len(st.jsonFields) > 0 && len(st.name) >= 6 {
			exportedJSON = append(exportedJSON, st)
		}
	}
	if len(exportedJSON) == 0 {
		return nil
	}

	srcDir := path.Dir(src.relPath)
	tokens := make([][]byte, len(exportedJSON))
	for i, st := range exportedJSON {
		tokens[i] = []byte(src.pkgName + "." + st.name)
	}

	usersByStruct := make(map[string][]string)
	overflowed := make([]bool, len(exportedJSON))
	activeCount := len(exportedJSON)
	scanned := 0
	for _, f := range ctx.idx.allFiles {
		if activeCount == 0 || scanned >= maxCrossPkgGoFilesToScan {
			break
		}
		if !strings.HasSuffix(f, ".go") || strings.HasSuffix(f, "_test.go") || path.Dir(f) == srcDir || isGeneratedGoPath(f) {
			continue
		}
		scanned++
		raw := ctx.readFileCapped(f, maxDepFileReadBytes)
		if len(raw) == 0 || !bytesContainsAny(raw, tokens) {
			continue
		}
		for i, st := range exportedJSON {
			if overflowed[i] || !hasWordBytes(raw, tokens[i]) {
				continue
			}
			usersByStruct[st.name] = append(usersByStruct[st.name], f)
			if len(usersByStruct[st.name]) > maxCrossPkgStructFanout {
				overflowed[i] = true
				activeCount--
			}
		}
	}

	var deps []depReason
	for i, st := range exportedJSON {
		if overflowed[i] {
			continue
		}
		for _, u := range usersByStruct[st.name] {
			deps = append(deps, depReason{target: u, reason: fmt.Sprintf("использует экспортируемый Go-тип %s.%s", src.pkgName, st.name)})
		}
	}
	return deps
}

type partDepInfo struct {
	key, normKey                                             string
	planned                                                  []normalizedPlannedPath
	goProdDirs                                               map[string]bool
	goDirReserves, goProdFiles, goAllFiles                   []string
	tsProdFiles, tsAllFiles                                  []string
	firstOpenAPIPath, firstOrvalPath, firstSQLPath, firstDBG string
}

type partDepEdge struct {
	triggerPath, target, reason string
}

func (p partDepInfo) ownsGoProdPkg(relPkg string) bool {
	if p.goProdDirs[relPkg] {
		return true
	}
	for _, dir := range p.goDirReserves {
		if relPkg == dir || strings.HasPrefix(relPkg, dir+"/") {
			return true
		}
	}
	return false
}

func checkMissingPartDependencies(repoDir string, idx *repoTreeIndex, parts []PlanPreflightPart) []PlanPreflightWarning {
	if idx == nil || len(parts) < 2 {
		return nil
	}
	ctx := &depAnalysisCtx{
		repoDir:   repoDir,
		idx:       idx,
		goCache:   make(map[string]*goFileSummary),
		fileBytes: make(map[string][]byte),
	}
	modPath := readGoModulePath(ctx)
	infos := buildPartDepInfos(ctx, parts)
	declared := buildTransitiveDepends(parts)

	var warnings []PlanPreflightWarning
	for i, consumer := range infos {
		if consumer.normKey == "" || len(consumer.planned) == 0 {
			continue
		}
		for j, producer := range infos {
			if i == j || producer.normKey == "" || producer.normKey == consumer.normKey {
				continue
			}
			if declared[consumer.normKey][producer.normKey] {
				continue
			}
			edges := detectPartDepEdges(ctx, modPath, consumer, producer)
			if len(edges) == 0 {
				continue
			}
			warnings = append(warnings, formatMissingPartDepWarning(consumer.key, producer.key, edges))
		}
	}
	return warnings
}

func buildPartDepInfos(ctx *depAnalysisCtx, parts []PlanPreflightPart) []partDepInfo {
	infos := make([]partDepInfo, len(parts))
	for i, part := range parts {
		key := strings.TrimSpace(part.Part)
		info := partDepInfo{
			key:        key,
			normKey:    strings.ToUpper(key),
			planned:    normalizePlannedPaths(part.Paths),
			goProdDirs: make(map[string]bool),
		}
		for _, p := range info.planned {
			if p.isDir {
				if isGoPackageDirPath(ctx, p.clean) || !ctx.hasDir(p.clean) {
					info.goDirReserves = append(info.goDirReserves, p.clean)
				}
			} else if strings.HasSuffix(p.clean, ".go") {
				info.goAllFiles = append(info.goAllFiles, p.clean)
				if !strings.HasSuffix(p.clean, "_test.go") {
					info.goProdDirs[path.Dir(p.clean)] = true
					if ctx.hasFile(p.clean) {
						info.goProdFiles = append(info.goProdFiles, p.clean)
					}
				}
			} else if strings.HasSuffix(p.lower, ".ts") || strings.HasSuffix(p.lower, ".tsx") {
				if ctx.hasFile(p.clean) {
					info.tsAllFiles = append(info.tsAllFiles, p.clean)
				}
				if isWebSourceModulePath(p.clean) {
					info.tsProdFiles = append(info.tsProdFiles, p.clean)
				}
			}
			recordPipelineMarkers(&info, p)
		}
		infos[i] = info
	}
	return infos
}

func recordPipelineMarkers(info *partDepInfo, p normalizedPlannedPath) {
	if info.firstOpenAPIPath == "" && (p.clean == openAPISpecPath || p.clean == openAPIGenScriptPath) {
		info.firstOpenAPIPath = p.clean
	}
	if info.firstOrvalPath == "" && (p.clean == orvalGeneratedDir || strings.HasPrefix(p.clean, orvalGeneratedDirPath)) {
		info.firstOrvalPath = p.clean
	}
	if info.firstSQLPath == "" && (strings.HasSuffix(p.lower, ".sql") || strings.Contains("/"+p.lower+"/", "/sql/")) {
		info.firstSQLPath = p.clean
	}
	if info.firstDBG == "" && (strings.HasSuffix(p.lower, "/dbgen") || strings.Contains("/"+p.lower+"/", "/dbgen/")) {
		info.firstDBG = p.clean
	}
}

func buildTransitiveDepends(parts []PlanPreflightPart) map[string]map[string]bool {
	direct := make(map[string][]string, len(parts))
	for _, part := range parts {
		src := strings.ToUpper(strings.TrimSpace(part.Part))
		if src == "" {
			continue
		}
		for _, dep := range part.Depends {
			if norm := strings.ToUpper(strings.TrimSpace(dep)); norm != "" && norm != src {
				direct[src] = append(direct[src], norm)
			}
		}
	}
	closure := make(map[string]map[string]bool, len(direct))
	for src := range direct {
		visited := make(map[string]bool)
		stack := slices.Clone(direct[src])
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if visited[cur] {
				continue
			}
			visited[cur] = true
			stack = append(stack, direct[cur]...)
		}
		closure[src] = visited
	}
	return closure
}

func detectPartDepEdges(ctx *depAnalysisCtx, modPath string, consumer, producer partDepInfo) []partDepEdge {
	var edges []partDepEdge
	if modPath != "" {
		modPrefix := modPath + "/"
		for _, cf := range consumer.goAllFiles {
			if !ctx.hasFile(cf) {
				continue
			}
			for _, imp := range parseGoFileImports(ctx, cf) {
				relPkg, ok := strings.CutPrefix(imp, modPrefix)
				if !ok || relPkg == "" || consumer.ownsGoProdPkg(relPkg) || !producer.ownsGoProdPkg(relPkg) {
					continue
				}
				edges = append(edges, partDepEdge{
					triggerPath: cf,
					target:      relPkg + "/",
					reason:      fmt.Sprintf("импортирует Go-пакет %s из %s", relPkg, producer.key),
				})
			}
		}
	}
	edges = append(edges, detectSamePkgGoDepEdges(ctx, consumer, producer)...)
	edges = append(edges, detectWebAndPipelineDepEdges(ctx, consumer, producer)...)
	return edges
}
