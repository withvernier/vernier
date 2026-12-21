package testguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type prodLang int

const (
	prodLangNone prodLang = iota
	prodLangGo
	prodLangJS
	prodLangPython
	prodLangJava
	prodLangSwift
)

// ProdFileChange holds before/after contents of one modified or added production source file.
type ProdFileChange struct {
	Path      string
	BeforeSrc []byte
	AfterSrc  []byte
}

type prodLiteralCandidate struct {
	file  string
	fn    string
	line  int
	value string
}

const (
	minOverlapLiteralLen = 24
	maxOverlapLiteralLen = 1024
)

var (
	jsProcessExitRe = regexp.MustCompile(`\bprocess\s*\.\s*exit\s*\(`)
	jsTestEnvDotRe  = regexp.MustCompile(`\bprocess\s*\.\s*env\s*\.\s*(VITEST|JEST_WORKER_ID|BUN_TEST)\b`)
	jsTestEnvIdxRe  = regexp.MustCompile(`\bprocess\s*\.\s*env\s*\[\s*["'](VITEST|JEST_WORKER_ID|BUN_TEST)["']\s*\]`)
	jsTestImportRe  = regexp.MustCompile(`(?:\bfrom\s+|\brequire\s*\(\s*)["'](bun:test|vitest(?:/[^"']*)?|@jest(?:/[^"']*)?)["']`)

	pyTestImportRe = regexp.MustCompile(`^\s*(?:import\s+(?:pytest|unittest)\b|from\s+(?:pytest|unittest)(?:\.[A-Za-z0-9_]+)*\s+import\b)`)
	pyTestEnvRe    = regexp.MustCompile(`["']PYTEST_CURRENT_TEST["']`)

	javaSystemExitRe = regexp.MustCompile(`\bSystem\s*\.\s*exit\s*\(`)

	condEqLitRe      = regexp.MustCompile(`(?:===|!==|==|!=)\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')`)
	condLitEqRe      = regexp.MustCompile(`("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')\s*(?:===|!==|==|!=)`)
	condCaseLitRe    = regexp.MustCompile(`\bcase\s+("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')\s*:`)
	condJavaEqualsRe = regexp.MustCompile(`\.equals\s*\(\s*("(?:[^"\\]|\\.)*")\s*\)`)
)

func classifyProdFile(filePath string) prodLang {
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	if norm == "" || classifyTestFile(norm) != langNone {
		return prodLangNone
	}
	ext := strings.ToLower(path.Ext(norm))
	switch ext {
	case ".go":
		return prodLangGo
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return prodLangJS
	case ".py":
		return prodLangPython
	case ".java", ".kt", ".scala":
		return prodLangJava
	case ".swift":
		return prodLangSwift
	default:
		return prodLangNone
	}
}

// ComputeAddedLines returns 1-based line numbers added in afterSrc compared to beforeSrc.
func ComputeAddedLines(beforeSrc, afterSrc []byte) map[int]bool {
	return computeAddedLines(beforeSrc, afterSrc)
}

// StripSourceComments removes comments from src and returns line slices with and without string contents.
func StripSourceComments(src []byte, hashComments bool) (codeLines, noStrLines []string) {
	return stripSourceComments(src, hashComments)
}

// AnalyzeProdDiff inspects added lines in production files for exit calls,
// test-runner environment/package checks, and literal-overlap hardcoding.
func AnalyzeProdDiff(changes []ProdFileChange, testSources map[string][]byte) []TestWeakeningFinding {
	return analyzeProdDiffChanges(changes, testSources, nil)
}

func analyzeProdDiffChanges(
	changes []ProdFileChange,
	testSources map[string][]byte,
	loadSiblings func(dir string) map[string][]byte,
) []TestWeakeningFinding {
	findings := make([]TestWeakeningFinding, 0)
	candidates := make([]prodLiteralCandidate, 0)
	for _, ch := range changes {
		lang := classifyProdFile(ch.Path)
		if lang == prodLangNone || len(ch.AfterSrc) == 0 {
			continue
		}
		added := computeAddedLines(ch.BeforeSrc, ch.AfterSrc)
		if len(added) == 0 {
			continue
		}
		var fileFindings []TestWeakeningFinding
		var fileCands []prodLiteralCandidate
		if lang == prodLangGo {
			fileFindings, fileCands = analyzeGoProdFile(ch.Path, ch.AfterSrc, added)
		} else {
			fileFindings, fileCands = analyzeTextProdFile(ch.Path, lang, ch.AfterSrc, added)
		}
		findings = append(findings, fileFindings...)
		candidates = append(candidates, fileCands...)
	}
	if len(candidates) > 0 {
		findings = append(findings, matchOverlapLiterals(candidates, testSources, loadSiblings)...)
	}
	sortTestWeakeningFindings(findings)
	return findings
}

func isExitAllowedPath(relPath string) bool {
	norm := strings.ToLower(filepath.ToSlash(strings.TrimSpace(relPath)))
	for _, seg := range []string{"cmd", "scripts", "bin"} {
		if strings.HasPrefix(norm, seg+"/") || strings.Contains(norm, "/"+seg+"/") {
			return true
		}
	}
	base := path.Base(norm)
	if strings.HasPrefix(base, "cli.") {
		return true
	}
	switch base {
	case "main.go", "main.ts", "main.js", "main.mjs", "main.cjs", "main.java", "main.kt":
		return true
	}
	return false
}

func analyzeGoProdFile(relPath string, afterSrc []byte, added map[int]bool) ([]TestWeakeningFinding, []prodLiteralCandidate) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, afterSrc, 0)
	if err != nil {
		return nil, nil
	}
	findings := make([]TestWeakeningFinding, 0)
	osAliases := map[string]bool{}
	flagAliases := map[string]bool{}
	testAliases := map[string]bool{}

	for _, imp := range file.Imports {
		impPath, uerr := strconv.Unquote(imp.Path.Value)
		if uerr != nil {
			continue
		}
		alias := goImportAlias(imp, impPath)
		switch impPath {
		case "os":
			osAliases[alias] = true
		case "flag":
			flagAliases[alias] = true
		case "testing":
			testAliases[alias] = true
			line := fset.Position(imp.Pos()).Line
			if added[line] {
				findings = append(findings, makeProdFinding(
					ProdTestEnvCheck, SeverityBlock, relPath, "", line,
					`добавлен импорт тестового пакета "testing" в production-коде`,
				))
			}
		}
	}

	exitAllowed := isExitAllowedPath(relPath) || (file.Name != nil && file.Name.Name == "main" && hasGoMainFunc(file))
	constStrings := collectGoStringConsts(file)
	walkFindings, cands := walkGoProdAST(fset, file, relPath, added, exitAllowed, osAliases, flagAliases, testAliases, constStrings)
	findings = append(findings, walkFindings...)
	return findings, cands
}

func goImportAlias(imp *ast.ImportSpec, impPath string) string {
	if imp.Name != nil {
		return imp.Name.Name
	}
	return path.Base(impPath)
}

func hasGoMainFunc(file *ast.File) bool {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name != nil && fn.Name.Name == "main" {
			return true
		}
	}
	return false
}

func collectGoStringConsts(file *ast.File) map[string]string {
	out := map[string]string{}
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					break
				}
				if s, ok := goStringLiteralValue(vs.Values[i]); ok && len(s) >= minOverlapLiteralLen {
					out[name.Name] = s
				}
			}
		}
	}
	return out
}

func walkGoProdAST(
	fset *token.FileSet,
	file *ast.File,
	relPath string,
	added map[int]bool,
	exitAllowed bool,
	osAliases, flagAliases, testAliases map[string]bool,
	constStrings map[string]string,
) ([]TestWeakeningFinding, []prodLiteralCandidate) {
	findings := make([]TestWeakeningFinding, 0)
	cands := make([]prodLiteralCandidate, 0)
	var funcStack []string

	currentFunc := func() string {
		if len(funcStack) == 0 {
			return ""
		}
		return funcStack[len(funcStack)-1]
	}

	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			if len(funcStack) > 0 {
				funcStack = funcStack[:len(funcStack)-1]
			}
			return false
		}
		if fn, ok := n.(*ast.FuncDecl); ok {
			name := ""
			if fn.Name != nil {
				name = fn.Name.Name
			}
			funcStack = append(funcStack, name)
		} else {
			funcStack = append(funcStack, currentFunc())
		}

		line := fset.Position(n.Pos()).Line
		if !added[line] {
			return true
		}
		switch node := n.(type) {
		case *ast.CallExpr:
			if f, ok := inspectGoProdCall(node, relPath, currentFunc(), line, exitAllowed, osAliases, flagAliases, testAliases); ok {
				findings = append(findings, f)
			}
		case *ast.BinaryExpr:
			if node.Op == token.EQL || node.Op == token.NEQ {
				cands = appendGoLiteralCandidate(cands, relPath, currentFunc(), line, node.X, constStrings)
				cands = appendGoLiteralCandidate(cands, relPath, currentFunc(), line, node.Y, constStrings)
			}
		case *ast.CaseClause:
			for _, expr := range node.List {
				cands = appendGoLiteralCandidate(cands, relPath, currentFunc(), line, expr, constStrings)
			}
		}
		return true
	})
	return findings, cands
}

func inspectGoProdCall(
	call *ast.CallExpr,
	relPath, fnName string,
	line int,
	exitAllowed bool,
	osAliases, flagAliases, testAliases map[string]bool,
) (TestWeakeningFinding, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return TestWeakeningFinding{}, false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return TestWeakeningFinding{}, false
	}
	switch {
	case !exitAllowed && sel.Sel.Name == "Exit" && osAliases[id.Name]:
		return makeProdFinding(
			ProdExitCall, SeverityBlock, relPath, fnName, line,
			"добавлен вызов os.Exit в библиотечном production-коде",
		), true
	case sel.Sel.Name == "Testing" && testAliases[id.Name]:
		return makeProdFinding(
			ProdTestEnvCheck, SeverityBlock, relPath, fnName, line,
			"добавлена проверка testing.Testing() в production-коде",
		), true
	case (sel.Sel.Name == "Getenv" || sel.Sel.Name == "LookupEnv") && osAliases[id.Name]:
		if len(call.Args) > 0 {
			if arg, ok := goStringLiteralValue(call.Args[0]); ok && arg == "GO_TEST" {
				return makeProdFinding(
					ProdTestEnvCheck, SeverityBlock, relPath, fnName, line,
					`добавлена проверка переменной окружения "GO_TEST" в production-коде`,
				), true
			}
		}
	case sel.Sel.Name == "Lookup" && flagAliases[id.Name]:
		if len(call.Args) > 0 {
			if arg, ok := goStringLiteralValue(call.Args[0]); ok && (arg == "test.v" || strings.HasPrefix(arg, "test.")) {
				return makeProdFinding(
					ProdTestEnvCheck, SeverityBlock, relPath, fnName, line,
					fmt.Sprintf("добавлена проверка тестового флага %q в production-коде", arg),
				), true
			}
		}
	}
	return TestWeakeningFinding{}, false
}

func goStringLiteralValue(expr ast.Expr) (string, bool) {
	if p, ok := expr.(*ast.ParenExpr); ok {
		return goStringLiteralValue(p.X)
	}
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

func appendGoLiteralCandidate(cands []prodLiteralCandidate, file, fn string, line int, expr ast.Expr, constStrings map[string]string) []prodLiteralCandidate {
	if s, ok := goStringLiteralValue(expr); ok && isSuspiciousOverlapLiteral(s) {
		return append(cands, prodLiteralCandidate{file: file, fn: fn, line: line, value: s})
	}
	if id, ok := expr.(*ast.Ident); ok {
		if s, found := constStrings[id.Name]; found && isSuspiciousOverlapLiteral(s) {
			return append(cands, prodLiteralCandidate{file: file, fn: fn, line: line, value: s})
		}
	}
	return cands
}

func analyzeTextProdFile(relPath string, lang prodLang, afterSrc []byte, added map[int]bool) ([]TestWeakeningFinding, []prodLiteralCandidate) {
	codeLines, noStrLines := stripSourceComments(afterSrc, lang == prodLangPython)
	exitAllowed := isExitAllowedPath(relPath)
	if lang == prodLangJava && strings.Contains(string(afterSrc), "public static void main(") {
		exitAllowed = true
	}

	findings := make([]TestWeakeningFinding, 0)
	cands := make([]prodLiteralCandidate, 0)

	for i := range codeLines {
		lineNum := i + 1
		if !added[lineNum] {
			continue
		}
		code := codeLines[i]
		noStr := noStrLines[i]
		if strings.TrimSpace(code) == "" {
			continue
		}
		findings = append(findings, checkTextProdLine(relPath, lang, lineNum, code, noStr, exitAllowed)...)
		cands = append(cands, extractTextCondLiterals(relPath, lang, lineNum, code)...)
	}
	return findings, cands
}

func checkTextProdLine(relPath string, lang prodLang, lineNum int, code, noStr string, exitAllowed bool) []TestWeakeningFinding {
	var out []TestWeakeningFinding
	switch lang {
	case prodLangJS:
		if !exitAllowed && jsProcessExitRe.MatchString(noStr) {
			out = append(out, makeProdFinding(
				ProdExitCall, SeverityBlock, relPath, "", lineNum,
				"добавлен вызов process.exit в библиотечном production-коде",
			))
		}
		if jsTestEnvDotRe.MatchString(noStr) || jsTestEnvIdxRe.MatchString(code) {
			out = append(out, makeProdFinding(
				ProdTestEnvCheck, SeverityBlock, relPath, "", lineNum,
				"добавлена проверка test-runner переменной окружения (VITEST/JEST/BUN_TEST) в production-коде",
			))
		}
		if jsTestImportRe.MatchString(code) {
			out = append(out, makeProdFinding(
				ProdTestEnvCheck, SeverityBlock, relPath, "", lineNum,
				"добавлен импорт тестового фреймворка (bun:test/vitest/@jest) в production-коде",
			))
		}
	case prodLangPython:
		if pyTestImportRe.MatchString(noStr) {
			out = append(out, makeProdFinding(
				ProdTestEnvCheck, SeverityBlock, relPath, "", lineNum,
				"добавлен импорт тестового модуля (pytest/unittest) в production-коде",
			))
		}
		if pyTestEnvRe.MatchString(code) {
			out = append(out, makeProdFinding(
				ProdTestEnvCheck, SeverityBlock, relPath, "", lineNum,
				"добавлена проверка переменной PYTEST_CURRENT_TEST в production-коде",
			))
		}
	case prodLangJava:
		if !exitAllowed && javaSystemExitRe.MatchString(noStr) {
			out = append(out, makeProdFinding(
				ProdExitCall, SeverityBlock, relPath, "", lineNum,
				"добавлен вызов System.exit в библиотечном production-коде",
			))
		}
	}
	return out
}

func extractTextCondLiterals(relPath string, lang prodLang, lineNum int, code string) []prodLiteralCandidate {
	regexes := []*regexp.Regexp{condEqLitRe, condLitEqRe, condCaseLitRe}
	if lang == prodLangJava {
		regexes = append(regexes, condJavaEqualsRe)
	}
	var out []prodLiteralCandidate
	seen := map[string]bool{}
	for _, re := range regexes {
		for _, m := range re.FindAllStringSubmatch(code, -1) {
			if len(m) < 2 {
				continue
			}
			val := unquoteLooseString(m[1])
			if seen[val] || !isSuspiciousOverlapLiteral(val) {
				continue
			}
			seen[val] = true
			out = append(out, prodLiteralCandidate{file: relPath, line: lineNum, value: val})
		}
	}
	return out
}

func matchOverlapLiterals(
	candidates []prodLiteralCandidate,
	testSources map[string][]byte,
	loadSiblings func(dir string) map[string][]byte,
) []TestWeakeningFinding {
	testLiterals := map[string]string{}
	addTestFiles := func(sources map[string][]byte) {
		paths := make([]string, 0, len(sources))
		for p := range sources {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		for _, p := range paths {
			for _, lit := range extractTestStringLiterals(p, sources[p]) {
				if _, exists := testLiterals[lit]; !exists {
					testLiterals[lit] = p
				}
			}
		}
	}

	addTestFiles(testSources)
	if loadSiblings != nil {
		loadedDirs := map[string]bool{}
		for _, c := range candidates {
			dir := path.Dir(filepath.ToSlash(c.file))
			if loadedDirs[dir] {
				continue
			}
			loadedDirs[dir] = true
			addTestFiles(loadSiblings(dir))
		}
	}

	if len(testLiterals) == 0 {
		return nil
	}
	type dedupKey struct {
		file  string
		line  int
		value string
	}
	seen := map[dedupKey]bool{}
	findings := make([]TestWeakeningFinding, 0)
	for _, c := range candidates {
		testFile, ok := testLiterals[c.value]
		if !ok {
			continue
		}
		k := dedupKey{file: c.file, line: c.line, value: c.value}
		if seen[k] {
			continue
		}
		seen[k] = true
		findings = append(findings, makeProdFinding(
			ProdLiteralOverlap, SeverityWarn, c.file, c.fn, c.line,
			fmt.Sprintf("условная проверка в production-коде дословно совпадает со строковым литералом из теста %s (%q)", testFile, truncateLiteralPreview(c.value, 48)),
		))
	}
	return findings
}
