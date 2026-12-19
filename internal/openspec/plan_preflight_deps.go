package openspec

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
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

type goStructDecl struct {
	name, bodyType                 string
	exported, hasFields            bool
	jsonFields, requiredJSONFields []string
}

type goFileSummary struct {
	relPath, pkgName         string
	structs                  []goStructDecl
	structByName             map[string]goStructDecl
	domainConsts, funcDecls  []string
	usedTypes                []string
	usedIdents, calledFuncs  map[string]bool
	humaBodies               map[string]bool
	registersAPI, registersH bool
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

func (ctx *depAnalysisCtx) parseGoFile(relPath string) *goFileSummary {
	if cached, ok := ctx.goCache[relPath]; ok {
		return cached
	}
	raw := ctx.readFileCapped(relPath, maxDepFileReadBytes)
	file, err := parser.ParseFile(token.NewFileSet(), relPath, raw, 0)
	if len(raw) == 0 || err != nil {
		ctx.goCache[relPath] = nil
		return nil
	}
	summary := &goFileSummary{
		relPath: relPath, pkgName: file.Name.Name,
		structByName: make(map[string]goStructDecl), usedIdents: make(map[string]bool),
		calledFuncs: make(map[string]bool), humaBodies: make(map[string]bool),
	}
	declaredTypes := make(map[string]bool)
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			collectGenDeclSummary(d, summary, declaredTypes)
		case *ast.FuncDecl:
			if d.Name != nil && len(d.Name.Name) >= 6 && d.Name.Name != "init" && d.Name.Name != "main" {
				summary.funcDecls = append(summary.funcDecls, d.Name.Name)
			}
		}
	}
	usedTypeSet := make(map[string]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.Ident:
			if len(node.Name) >= 3 {
				summary.usedIdents[node.Name] = true
			}
		case *ast.CallExpr:
			recordCallSummary(node, summary)
		case *ast.CompositeLit:
			if id, ok := node.Type.(*ast.Ident); ok && !declaredTypes[id.Name] && !isGoBuiltinIdent(id.Name) {
				usedTypeSet[id.Name] = true
			}
		case *ast.Field:
			collectTypeIdent(node.Type, declaredTypes, usedTypeSet)
		case *ast.ValueSpec:
			collectTypeIdent(node.Type, declaredTypes, usedTypeSet)
		}
		return true
	})
	for name := range usedTypeSet {
		summary.usedTypes = append(summary.usedTypes, name)
	}
	slices.Sort(summary.usedTypes)
	ctx.goCache[relPath] = summary
	return summary
}

func collectGenDeclSummary(d *ast.GenDecl, summary *goFileSummary, declaredTypes map[string]bool) {
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.TypeSpec:
			if s.Name == nil {
				continue
			}
			declaredTypes[s.Name.Name] = true
			if st, ok := s.Type.(*ast.StructType); ok {
				decl := extractGoStructDecl(s.Name.Name, st)
				summary.structs = append(summary.structs, decl)
				summary.structByName[decl.name] = decl
				if decl.bodyType != "" {
					summary.humaBodies[decl.bodyType] = true
				}
			}
		case *ast.ValueSpec:
			if d.Tok != token.CONST {
				continue
			}
			for _, id := range s.Names {
				if isDomainCodeConst(id.Name) {
					summary.domainConsts = append(summary.domainConsts, id.Name)
				}
			}
		}
	}
}

func extractGoStructDecl(name string, st *ast.StructType) goStructDecl {
	decl := goStructDecl{name: name, exported: ast.IsExported(name), hasFields: st.Fields != nil && len(st.Fields.List) > 0}
	if st.Fields == nil {
		return decl
	}
	for _, field := range st.Fields.List {
		if len(field.Names) == 1 && field.Names[0].Name == "Body" {
			if bodyName := unwrapNamedType(field.Type); bodyName != "" {
				decl.bodyType = bodyName
			}
		}
		if field.Tag == nil {
			continue
		}
		tag := reflect.StructTag(strings.Trim(field.Tag.Value, "`"))
		parts := strings.Split(tag.Get("json"), ",")
		fieldKey := strings.TrimSpace(parts[0])
		if fieldKey == "" || fieldKey == "-" {
			continue
		}
		decl.jsonFields = append(decl.jsonFields, fieldKey)
		if !slices.Contains(parts[1:], "omitempty") && !strings.EqualFold(tag.Get("required"), "false") {
			decl.requiredJSONFields = append(decl.requiredJSONFields, fieldKey)
		}
	}
	return decl
}

func recordCallSummary(call *ast.CallExpr, summary *goFileSummary) {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		summary.calledFuncs[fn.Name] = true
		if fn.Name == "RegisterFeatureAPI" {
			summary.registersAPI, summary.registersH = true, true
		} else if fn.Name == "RegisterFeatureMux" || fn.Name == "RegisterRouteACL" {
			summary.registersAPI = true
		}
	case *ast.SelectorExpr:
		summary.calledFuncs[fn.Sel.Name] = true
		if pkg, ok := fn.X.(*ast.Ident); ok && pkg.Name == "huma" && fn.Sel.Name == "Register" {
			summary.registersAPI, summary.registersH = true, true
		}
		if fn.Sel.Name == "HandleFunc" || fn.Sel.Name == "Handle" {
			summary.registersAPI = true
		}
	}
}

func collectTypeIdent(expr ast.Expr, declared map[string]bool, out map[string]bool) {
	switch t := expr.(type) {
	case *ast.Ident:
		if len(t.Name) >= 4 && !declared[t.Name] && !isGoBuiltinIdent(t.Name) {
			out[t.Name] = true
		}
	case *ast.StarExpr:
		collectTypeIdent(t.X, declared, out)
	case *ast.ArrayType:
		collectTypeIdent(t.Elt, declared, out)
	case *ast.MapType:
		collectTypeIdent(t.Key, declared, out)
		collectTypeIdent(t.Value, declared, out)
	}
}

func unwrapNamedType(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		if !isGoBuiltinIdent(t.Name) {
			return t.Name
		}
	case *ast.StarExpr:
		return unwrapNamedType(t.X)
	case *ast.ArrayType:
		return unwrapNamedType(t.Elt)
	}
	return ""
}

func (ctx *depAnalysisCtx) readFileCapped(relPath string, capBytes int64) []byte {
	if cached, ok := ctx.fileBytes[relPath]; ok {
		return cached
	}
	f, err := os.Open(filepath.Join(ctx.repoDir, filepath.FromSlash(relPath)))
	if err != nil {
		ctx.fileBytes[relPath] = nil
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, capBytes))
	if err != nil {
		data = nil
	}
	ctx.fileBytes[relPath] = data
	return data
}

func (ctx *depAnalysisCtx) hasFile(rel string) bool { _, ok := ctx.idx.files[rel]; return ok }
func (ctx *depAnalysisCtx) hasDir(rel string) bool  { _, ok := ctx.idx.dirs[rel]; return ok }
