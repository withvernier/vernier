package factsheet

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/gitcheck/testguard"
	"vernier/internal/langast"
)

var excludedStandardMethods = map[string]bool{
	"main":          true,
	"init":          true,
	"String":        true,
	"Error":         true,
	"ServeHTTP":     true,
	"MarshalJSON":   true,
	"UnmarshalJSON": true,
	"Read":          true,
	"Write":         true,
	"Close":         true,
	"Run":           true,
	"AfterApply":    true,
}

var (
	sqlCreateTableRe = regexp.MustCompile(`(?i)\bCREATE\s+(?:TEMP(?:ORARY)?\s+|UNLOGGED\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:["` + "`" + `]?[A-Za-z_][A-Za-z0-9_]*["` + "`" + `]?\s*\.\s*)?["` + "`" + `]?([A-Za-z_][A-Za-z0-9_]*)["` + "`" + `]?`)
	sqlcNameRe       = regexp.MustCompile(`(?m)^--\s*name:\s*([A-Za-z_][A-Za-z0-9_]*)\s+:(?:one|many|exec|execrows|execresult|batchexec|batchone|batchmany|copyfrom)\b`)
)

type newExportCandidate struct {
	file string
	line int
	name string
	qual string
	kind string
}

type newRouteCandidate struct {
	file   string
	line   int
	method string
	path   string
	probe  string
}

type newSQLCandidate struct {
	file string
	line int
	kind string
	name string
}

type unwiredPlan struct {
	exports       []newExportCandidate
	routes        []newRouteCandidate
	sqlItems      []newSQLCandidate
	wordTokens    []string
	literalTokens []string
}

func planUnwiredChecks(state *diffState) unwiredPlan {
	var plan unwiredPlan
	for i := range state.files {
		cf := &state.files[i]
		if cf.isTest || cf.isGenerated || cf.status == "D" {
			continue
		}
		if strings.HasSuffix(strings.ToLower(cf.path), ".sql") {
			items := extractNewSQLItems(cf)
			plan.sqlItems = append(plan.sqlItems, items...)
			for _, it := range items {
				plan.wordTokens = append(plan.wordTokens, it.name)
			}
			continue
		}
		if !isGoOrTS(cf.lang) {
			continue
		}
		if !isBarrelFile(cf.path) && cf.hasAfterOutline {
			exps := extractNewExports(cf)
			plan.exports = append(plan.exports, exps...)
			for _, ex := range exps {
				plan.wordTokens = append(plan.wordTokens, ex.name)
			}
		}
		routes := extractNewRoutes(cf)
		plan.routes = append(plan.routes, routes...)
		for _, r := range routes {
			if r.probe != "" {
				plan.literalTokens = append(plan.literalTokens, r.probe)
			}
		}
	}
	return plan
}

func extractNewExports(cf *changedFile) []newExportCandidate {
	before := map[string]bool{}
	if cf.hasBeforeOutline {
		for _, sym := range flattenExportedSymbols(cf.beforeOutline.Symbols) {
			before[sym.Qualified] = true
		}
	}
	var out []newExportCandidate
	for _, sym := range flattenExportedSymbols(cf.afterOutline.Symbols) {
		if before[sym.Qualified] || excludedStandardMethods[sym.Name] || len(sym.Name) < 2 {
			continue
		}
		out = append(out, newExportCandidate{
			file: cf.path,
			line: sym.StartLine,
			name: sym.Name,
			qual: sym.Qualified,
			kind: sym.Kind,
		})
	}
	return out
}

func flattenExportedSymbols(syms []langast.SymbolOutline) []langast.SymbolOutline {
	var out []langast.SymbolOutline
	var walk func([]langast.SymbolOutline)
	walk = func(list []langast.SymbolOutline) {
		for _, s := range list {
			if s.Exported && s.Name != "" {
				cp := s
				if cp.Qualified == "" {
					cp.Qualified = cp.Name
				}
				cp.Children = nil
				out = append(out, cp)
			}
			if len(s.Children) > 0 {
				walk(s.Children)
			}
		}
	}
	walk(syms)
	return out
}

func extractNewRoutes(cf *changedFile) []newRouteCandidate {
	afterCalls, _, err := langast.ExtractHTTPCalls(cf.path, cf.afterSrc)
	if err != nil || len(afterCalls) == 0 {
		return nil
	}
	beforeSet := map[string]bool{}
	if len(cf.beforeSrc) > 0 {
		if beforeCalls, _, berr := langast.ExtractHTTPCalls(cf.path, cf.beforeSrc); berr == nil {
			for _, c := range beforeCalls {
				if c.Server && c.Path != "" {
					beforeSet[routeKey(c.Method, c.Path)] = true
				}
			}
		}
	}
	seen := map[string]bool{}
	var out []newRouteCandidate
	for _, c := range afterCalls {
		if !c.Server || c.Path == "" {
			continue
		}
		k := routeKey(c.Method, c.Path)
		if beforeSet[k] || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, newRouteCandidate{
			file:   cf.path,
			line:   c.Source.Line,
			method: c.Method,
			path:   c.Path,
			probe:  routeStaticProbe(c.Path),
		})
	}
	return out
}

func routeKey(method, routePath string) string {
	return strings.ToUpper(strings.TrimSpace(method)) + " " + langast.HTTPPattern(routePath)
}

func routeStaticProbe(routePath string) string {
	segments := strings.Split(routePath, "/")
	var staticSegs []string
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		if strings.HasPrefix(seg, ":") || (strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}")) {
			break
		}
		staticSegs = append(staticSegs, seg)
	}
	if len(staticSegs) == 0 {
		return ""
	}
	return "/" + strings.Join(staticSegs, "/")
}

func extractNewSQLItems(cf *changedFile) []newSQLCandidate {
	beforeTables := findSQLRegexMap(sqlCreateTableRe, cf.beforeSrc)
	afterTables := findSQLRegexMatches(sqlCreateTableRe, cf.afterSrc)
	beforeQueries := findSQLRegexMap(sqlcNameRe, cf.beforeSrc)
	afterQueries := findSQLRegexMatches(sqlcNameRe, cf.afterSrc)

	var out []newSQLCandidate
	for _, m := range afterTables {
		if !beforeTables[strings.ToLower(m.name)] {
			out = append(out, newSQLCandidate{file: cf.path, line: m.line, kind: "sql_table", name: m.name})
		}
	}
	for _, m := range afterQueries {
		if !beforeQueries[strings.ToLower(m.name)] {
			out = append(out, newSQLCandidate{file: cf.path, line: m.line, kind: "sqlc_query", name: m.name})
		}
	}
	return out
}

type sqlMatch struct {
	name string
	line int
}

func findSQLRegexMap(re *regexp.Regexp, src []byte) map[string]bool {
	out := map[string]bool{}
	for _, m := range findSQLRegexMatches(re, src) {
		out[strings.ToLower(m.name)] = true
	}
	return out
}

func findSQLRegexMatches(re *regexp.Regexp, src []byte) []sqlMatch {
	if len(src) == 0 {
		return nil
	}
	idx := re.FindAllSubmatchIndex(src, -1)
	seen := map[string]bool{}
	out := make([]sqlMatch, 0, len(idx))
	for _, loc := range idx {
		if len(loc) < 4 || loc[2] < 0 || loc[3] < 0 {
			continue
		}
		name := string(src[loc[2]:loc[3]])
		lower := strings.ToLower(name)
		if name == "" || seen[lower] {
			continue
		}
		seen[lower] = true
		line := strings.Count(string(src[:loc[0]]), "\n") + 1
		out = append(out, sqlMatch{name: name, line: line})
	}
	return out
}

func resolveUnwired(
	ctx context.Context,
	repo gitcmd.Repo,
	head string,
	state *diffState,
	plan unwiredPlan,
	wordHits map[string]map[string]int,
	literalHits map[string]map[string]int,
	sheet *FactSheet,
) error {
	// 1. Exported Go/TS symbols
	declCodeCache := map[string]string{}
	for _, ex := range plan.exports {
		prodRefs, testRefs := countSymbolRefs(ex, state, wordHits[ex.name], declCodeCache)
		if prodRefs > 0 {
			continue
		}
		status := "unwired"
		if testRefs > 0 {
			status = "test_only"
		}
		sheet.UnwiredExports = append(sheet.UnwiredExports, UnwiredExport{
			File:     ex.file,
			Line:     ex.line,
			Symbol:   ex.qual,
			Kind:     ex.kind,
			Status:   status,
			ProdRefs: prodRefs,
			TestRefs: testRefs,
		})
	}
	slices.SortFunc(sheet.UnwiredExports, func(a, b UnwiredExport) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		return strings.Compare(a.Symbol, b.Symbol)
	})

	// 2. HTTP routes
	if err := resolveUnwiredRoutes(ctx, repo, head, state, plan.routes, literalHits, sheet); err != nil {
		return err
	}

	// 3. SQL tables and sqlc queries
	for _, item := range plan.sqlItems {
		if countSQLProdRefs(item, wordHits[item.name]) == 0 {
			sheet.UnwiredSQL = append(sheet.UnwiredSQL, UnwiredSQL{
				File: item.file,
				Line: item.line,
				Kind: item.kind,
				Name: item.name,
			})
		}
	}
	slices.SortFunc(sheet.UnwiredSQL, func(a, b UnwiredSQL) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return nil
}

func countSymbolRefs(ex newExportCandidate, state *diffState, hits map[string]int, declCodeCache map[string]string) (prodRefs, testRefs int) {
	for file := range hits {
		if langast.IsGeneratedPath(file) || strings.HasSuffix(strings.ToLower(file), ".sql") {
			continue
		}
		if file == ex.file {
			code, ok := declCodeCache[file]
			if !ok {
				if cf := state.fileByPath[file]; cf != nil {
					_, noStr := testguard.StripSourceComments(cf.afterSrc, false)
					code = strings.Join(noStr, "\n")
				}
				declCodeCache[file] = code
			}
			// One occurrence is the declaration itself; >=2 means another reference in the same file.
			if countWordOccurrences(code, ex.name) >= 2 {
				prodRefs++
			}
			continue
		}
		if langast.IsTestPath(file) || langast.HTTPTestFile(file) {
			testRefs++
		} else {
			prodRefs++
		}
	}
	return prodRefs, testRefs
}

func countWordOccurrences(text, word string) int {
	if text == "" || word == "" {
		return 0
	}
	count := 0
	for start := 0; start < len(text); {
		idx := strings.Index(text[start:], word)
		if idx < 0 {
			break
		}
		pos := start + idx
		end := pos + len(word)
		beforeOK := pos == 0 || !isIdentByte(text[pos-1])
		afterOK := end == len(text) || !isIdentByte(text[end])
		if beforeOK && afterOK {
			count++
		}
		start = end
	}
	return count
}

func isIdentByte(b byte) bool {
	return b == '_' || unicode.IsLetter(rune(b)) || unicode.IsDigit(rune(b))
}

func resolveUnwiredRoutes(
	ctx context.Context,
	repo gitcmd.Repo,
	head string,
	state *diffState,
	routes []newRouteCandidate,
	literalHits map[string]map[string]int,
	sheet *FactSheet,
) error {
	if len(routes) == 0 {
		return nil
	}
	// Gather candidate non-test prod files that mention any route probe to check for client calls.
	candSet := map[string]bool{}
	var specs []string
	for _, r := range routes {
		for file := range literalHits[r.probe] {
			if langast.IsGeneratedPath(file) || langast.IsTestPath(file) || langast.HTTPTestFile(file) {
				continue
			}
			if _, ok := state.fileByPath[file]; !ok && !candSet[file] {
				candSet[file] = true
				specs = append(specs, head+":"+file)
			}
		}
	}
	fetched, err := loadBlobsBatch(ctx, repo, specs)
	if err != nil {
		return err
	}
	clientCache := map[string][]langast.HTTPCall{}
	for _, r := range routes {
		if hasProdRouteClient(r, state, literalHits[r.probe], head, fetched, clientCache) {
			continue
		}
		sheet.UnwiredRoutes = append(sheet.UnwiredRoutes, UnwiredRoute{
			File:   r.file,
			Line:   r.line,
			Method: r.method,
			Path:   r.path,
		})
	}
	slices.SortFunc(sheet.UnwiredRoutes, func(a, b UnwiredRoute) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		return strings.Compare(a.Path, b.Path)
	})
	return nil
}

func hasProdRouteClient(
	r newRouteCandidate,
	state *diffState,
	hits map[string]int,
	head string,
	fetched map[string][]byte,
	clientCache map[string][]langast.HTTPCall,
) bool {
	for file := range hits {
		if langast.IsGeneratedPath(file) || langast.IsTestPath(file) || langast.HTTPTestFile(file) {
			continue
		}
		src := resolveRouteCandidateSource(file, state, head, fetched)
		if len(src) == 0 {
			continue
		}
		calls := cachedHTTPCalls(file, src, clientCache)
		if hasMatchingClientCall(calls, r) {
			return true
		}
		// Non-server Go prod file referencing the route path (e.g., http.NewRequest / client wrapper).
		if file != r.file && langast.DetectByPath(file) == langast.LangGo && !fileRegistersRoute(calls, r) {
			return true
		}
	}
	return false
}

func resolveRouteCandidateSource(file string, state *diffState, head string, fetched map[string][]byte) []byte {
	if cf := state.fileByPath[file]; cf != nil {
		return cf.afterSrc
	}
	return fetched[head+":"+file]
}

func cachedHTTPCalls(file string, src []byte, cache map[string][]langast.HTTPCall) []langast.HTTPCall {
	if calls, ok := cache[file]; ok {
		return calls
	}
	parsed, _, _ := langast.ExtractHTTPCalls(file, src)
	cache[file] = parsed
	return parsed
}

func hasMatchingClientCall(calls []langast.HTTPCall, r newRouteCandidate) bool {
	for _, c := range calls {
		if c.Server || c.Path == "" {
			continue
		}
		if langast.HTTPMatch(r.path, c.Path) >= 0 && (c.Method == "" || r.method == "" || c.Method == r.method) {
			return true
		}
	}
	return false
}

func fileRegistersRoute(calls []langast.HTTPCall, r newRouteCandidate) bool {
	for _, c := range calls {
		if c.Server && langast.HTTPMatch(r.path, c.Path) >= 0 {
			return true
		}
	}
	return false
}

func countSQLProdRefs(item newSQLCandidate, hits map[string]int) int {
	count := 0
	for file := range hits {
		if isSQLIgnoredRefPath(file, item) {
			continue
		}
		count++
	}
	return count
}

func isSQLIgnoredRefPath(file string, item newSQLCandidate) bool {
	norm := strings.ToLower(file)
	if langast.IsGeneratedPath(file) || langast.IsTestPath(file) || langast.HTTPTestFile(file) {
		return true
	}
	if strings.Contains(norm, "/dbgen/") || strings.HasPrefix(norm, "dbgen/") {
		return true
	}
	if file == item.file {
		return true
	}
	if item.kind == "sqlc_query" && strings.HasSuffix(norm, ".sql") {
		return true
	}
	if item.kind == "sql_table" && isMigrationPath(norm) {
		return true
	}
	return false
}

func isMigrationPath(lowerPath string) bool {
	if strings.Contains(lowerPath, "/migrations/") || strings.HasPrefix(lowerPath, "migrations/") {
		return true
	}
	dir := path.Dir(lowerPath)
	return dir == "migration" || strings.HasSuffix(dir, "/migration")
}
