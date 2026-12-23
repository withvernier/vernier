package testguard

import (
	"fmt"
	"go/ast"
	"go/token"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type analyzedTestFile struct {
	path           string
	lang           testLang
	beforeTests    map[string]testFuncSummary
	afterTests     map[string]testFuncSummary
	packageRemoved bool
}

type fileFuncKey struct {
	file string
	name string
}

type fileTestRef struct {
	file string
	lang testLang
	fn   testFuncSummary
}

func sameTestLangFamily(a, b testLang) bool {
	return normalizeTestLangFamily(a) == normalizeTestLangFamily(b)
}

func normalizeTestLangFamily(kind testLang) testLang {
	switch kind {
	case langTS, langTSX, langJS:
		return langJS
	default:
		return kind
	}
}

func isCleanTestRename(lang testLang, beforeFn, afterFn testFuncSummary) bool {
	if beforeFn.bodyHash == "" || afterFn.bodyHash == "" {
		return false
	}
	if lang == langGo && isExecutableGoTest(beforeFn) && !isExecutableGoTest(afterFn) {
		return false
	}
	return beforeFn.bodyHash == afterFn.bodyHash &&
		afterFn.assertions >= beforeFn.assertions &&
		len(afterFn.skipLines) <= len(beforeFn.skipLines)
}

func isCleanCrossPackageGoMove(beforeRef, afterRef fileTestRef) bool {
	if beforeRef.lang != langGo || afterRef.lang != langGo {
		return false
	}
	if !isExecutableGoTest(beforeRef.fn) || !isExecutableGoTest(afterRef.fn) || beforeRef.fn.name != afterRef.fn.name {
		return false
	}
	if path.Dir(filepath.ToSlash(beforeRef.file)) == path.Dir(filepath.ToSlash(afterRef.file)) {
		return false
	}
	if beforeRef.fn.bodyHash == "" || afterRef.fn.bodyHash == "" {
		return false
	}
	if afterRef.fn.assertions < beforeRef.fn.assertions {
		return false
	}
	if len(afterRef.fn.skipLines) > len(beforeRef.fn.skipLines) {
		return false
	}
	return preservesGoMoveBody(beforeRef.fn, afterRef.fn)
}

func compareAnalyzedTestFiles(files []analyzedTestFile) []TestWeakeningFinding {
	beforeMatched := map[fileFuncKey]bool{}
	afterMatched := map[fileFuncKey]bool{}
	findings := make([]TestWeakeningFinding, 0)

	// Pass 1: exact same-file name matches (existing skip & assertion-reduction rules).
	for _, f := range files {
		findings = append(findings, compareSameNameTests(f, beforeMatched, afterMatched)...)
	}

	// Pass 2: same-file clean renames matched by normalized bodyHash.
	for _, f := range files {
		matchSameFileRenames(f, beforeMatched, afterMatched)
	}

	// Pass 3: cross-file clean renames (e.g. git mv or moving tests between files).
	if len(files) > 1 {
		matchCrossFileRenames(files, beforeMatched, afterMatched)
	}

	// Pass 4: remaining unmatched deleted tests and newly added skipped tests.
	findings = append(findings, collectUnmatchedFindings(files, beforeMatched, afterMatched)...)

	sortTestWeakeningFindings(findings)
	for i := range findings {
		findings[i].Remediation = buildTestGuardRemediation(findings[i])
	}
	return findings
}

func compareSameNameTests(f analyzedTestFile, beforeMatched, afterMatched map[fileFuncKey]bool) []TestWeakeningFinding {
	findings := make([]TestWeakeningFinding, 0)
	for name, beforeFn := range f.beforeTests {
		afterFn, existed := f.afterTests[name]
		if !existed {
			continue
		}
		if f.lang == langGo && isExecutableGoTest(beforeFn) && !isExecutableGoTest(afterFn) {
			continue
		}
		key := fileFuncKey{file: f.path, name: name}
		beforeMatched[key] = true
		afterMatched[key] = true

		if len(afterFn.skipLines) > len(beforeFn.skipLines) {
			findings = append(findings, buildSkipFinding(f.path, f.lang, name, beforeFn.skipLines, afterFn.skipLines))
		}
		if beforeFn.assertions > 0 && afterFn.assertions < beforeFn.assertions {
			findings = append(findings, TestWeakeningFinding{
				Kind:        AssertionsReduced,
				File:        f.path,
				Function:    name,
				Line:        afterFn.line,
				BeforeCount: beforeFn.assertions,
				AfterCount:  afterFn.assertions,
				Message:     fmt.Sprintf("число проверок в %s сократилось с %d до %d", name, beforeFn.assertions, afterFn.assertions),
			})
		}
	}
	return findings
}

func matchSameFileRenames(f analyzedTestFile, beforeMatched, afterMatched map[fileFuncKey]bool) {
	deleted := sortedUnmatchedRefs(f.path, f.lang, f.beforeTests, beforeMatched)
	added := sortedUnmatchedRefs(f.path, f.lang, f.afterTests, afterMatched)
	if len(deleted) == 0 || len(added) == 0 {
		return
	}
	for _, d := range deleted {
		dKey := fileFuncKey{file: d.file, name: d.fn.name}
		for _, a := range added {
			aKey := fileFuncKey{file: a.file, name: a.fn.name}
			if afterMatched[aKey] {
				continue
			}
			if isCleanTestRename(d.lang, d.fn, a.fn) {
				beforeMatched[dKey] = true
				afterMatched[aKey] = true
				break
			}
		}
	}
}

func matchCrossFileRenames(files []analyzedTestFile, beforeMatched, afterMatched map[fileFuncKey]bool) {
	var deleted, added []fileTestRef
	for _, f := range files {
		deleted = append(deleted, sortedUnmatchedRefs(f.path, f.lang, f.beforeTests, beforeMatched)...)
		added = append(added, sortedUnmatchedRefs(f.path, f.lang, f.afterTests, afterMatched)...)
	}
	if len(deleted) == 0 || len(added) == 0 {
		return
	}
	sortFileTestRefs(deleted)
	sortFileTestRefs(added)

	matchPass := func(matches func(beforeRef, afterRef fileTestRef) bool) {
		for _, d := range deleted {
			dKey := fileFuncKey{file: d.file, name: d.fn.name}
			if beforeMatched[dKey] {
				continue
			}
			for _, a := range added {
				aKey := fileFuncKey{file: a.file, name: a.fn.name}
				if afterMatched[aKey] {
					continue
				}
				if !matches(d, a) {
					continue
				}
				beforeMatched[dKey] = true
				afterMatched[aKey] = true
				break
			}
		}
	}

	// Prefer exact function-name + bodyHash matches across files first (e.g. git mv),
	// then body-only renames, then clean cross-package Go moves with package/symbol renames.
	matchPass(func(d, a fileTestRef) bool {
		return sameTestLangFamily(d.lang, a.lang) && d.fn.name == a.fn.name && isCleanTestRename(d.lang, d.fn, a.fn)
	})
	matchPass(func(d, a fileTestRef) bool {
		return sameTestLangFamily(d.lang, a.lang) && isCleanTestRename(d.lang, d.fn, a.fn)
	})
	matchPass(isCleanCrossPackageGoMove)
}

func collectUnmatchedFindings(files []analyzedTestFile, beforeMatched, afterMatched map[fileFuncKey]bool) []TestWeakeningFinding {
	findings := make([]TestWeakeningFinding, 0)
	for _, f := range files {
		if f.packageRemoved {
			continue
		}
		for name, beforeFn := range f.beforeTests {
			if beforeMatched[fileFuncKey{file: f.path, name: name}] {
				continue
			}
			if f.lang == langGo && !isExecutableGoTest(beforeFn) && beforeFn.assertions == 0 && len(beforeFn.skipLines) == 0 {
				continue
			}
			findings = append(findings, TestWeakeningFinding{
				Kind:        TestDeleted,
				File:        f.path,
				Function:    name,
				Line:        beforeFn.line,
				BeforeCount: beforeFn.assertions,
				AfterCount:  0,
				Message:     fmt.Sprintf("удалена тестовая функция %s", name),
			})
		}
		for name, afterFn := range f.afterTests {
			if afterMatched[fileFuncKey{file: f.path, name: name}] {
				continue
			}
			if len(afterFn.skipLines) > 0 {
				findings = append(findings, buildSkipFinding(f.path, f.lang, name, nil, afterFn.skipLines))
			} else if afterFn.assertions == 0 && (f.lang != langGo || isExecutableGoTest(afterFn)) {
				findings = append(findings, TestWeakeningFinding{
					Kind:        AssertionsReduced,
					File:        f.path,
					Function:    name,
					Line:        afterFn.line,
					BeforeCount: 0,
					AfterCount:  0,
					Message:     fmt.Sprintf("новый тест %s не содержит проверок (0 assertions)", name),
				})
			}
		}
	}
	return findings
}

func buildSkipFinding(file string, lang testLang, name string, beforeLines, afterLines []int) TestWeakeningFinding {
	beforeSkips := len(beforeLines)
	afterSkips := len(afterLines)
	line := firstNewSkipLine(beforeLines, afterLines)
	skipMsg := fmt.Sprintf("добавлен пропуск теста в %s (было %d, стало %d)", name, beforeSkips, afterSkips)
	if lang == langGo {
		skipMsg = fmt.Sprintf("добавлен пропуск теста (t.Skip*) в %s (было %d, стало %d)", name, beforeSkips, afterSkips)
	}
	return TestWeakeningFinding{
		Kind:        TestSkipped,
		File:        file,
		Function:    name,
		Line:        line,
		BeforeCount: beforeSkips,
		AfterCount:  afterSkips,
		Message:     skipMsg,
	}
}

func sortedUnmatchedRefs(file string, lang testLang, tests map[string]testFuncSummary, matched map[fileFuncKey]bool) []fileTestRef {
	refs := make([]fileTestRef, 0, len(tests))
	for name, fn := range tests {
		if matched[fileFuncKey{file: file, name: name}] {
			continue
		}
		refs = append(refs, fileTestRef{file: file, lang: lang, fn: fn})
	}
	sortFileTestRefs(refs)
	return refs
}

func sortFileTestRefs(refs []fileTestRef) {
	slices.SortFunc(refs, func(a, b fileTestRef) int {
		if a.file != b.file {
			return strings.Compare(a.file, b.file)
		}
		if a.fn.name != b.fn.name {
			return strings.Compare(a.fn.name, b.fn.name)
		}
		return a.fn.line - b.fn.line
	})
}

func evalConstBool(expr ast.Expr) (bool, bool) {
	if expr == nil {
		return false, false
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return evalConstBool(e.X)
	case *ast.Ident:
		return e.Name == "true", e.Name == "true" || e.Name == "false"
	case *ast.UnaryExpr:
		if e.Op == token.NOT {
			v, ok := evalConstBool(e.X)
			return !v, ok
		}
	case *ast.BinaryExpr:
		return evalConstBinaryBool(e)
	}
	return false, false
}

func evalConstBinaryBool(e *ast.BinaryExpr) (bool, bool) {
	switch e.Op {
	case token.LAND:
		lv, lok := evalConstBool(e.X)
		rv, rok := evalConstBool(e.Y)
		if (lok && !lv) || (rok && !rv) {
			return false, true
		}
		return lv && rv, lok && rok
	case token.LOR:
		lv, lok := evalConstBool(e.X)
		rv, rok := evalConstBool(e.Y)
		if (lok && lv) || (rok && rv) {
			return true, true
		}
		return lv || rv, lok && rok
	case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
		if li, lok := evalConstInt(e.X); lok {
			if ri, rok := evalConstInt(e.Y); rok {
				return compareInts(e.Op, li, ri), true
			}
		}
		if ls, lok := evalConstString(e.X); lok {
			if rs, rok := evalConstString(e.Y); rok && (e.Op == token.EQL || e.Op == token.NEQ) {
				return (ls == rs) == (e.Op == token.EQL), true
			}
		}
		if lb, lok := evalConstBool(e.X); lok {
			if rb, rok := evalConstBool(e.Y); rok && (e.Op == token.EQL || e.Op == token.NEQ) {
				return (lb == rb) == (e.Op == token.EQL), true
			}
		}
	}
	return false, false
}

func compareInts(op token.Token, l, r int64) bool {
	switch op {
	case token.EQL:
		return l == r
	case token.NEQ:
		return l != r
	case token.LSS:
		return l < r
	case token.LEQ:
		return l <= r
	case token.GTR:
		return l > r
	default:
		return l >= r
	}
}

func evalConstInt(expr ast.Expr) (int64, bool) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return evalConstInt(e.X)
	case *ast.BasicLit:
		if e.Kind == token.INT {
			v, err := strconv.ParseInt(e.Value, 0, 64)
			return v, err == nil
		}
	case *ast.UnaryExpr:
		if v, ok := evalConstInt(e.X); ok {
			if e.Op == token.ADD {
				return v, true
			}
			if e.Op == token.SUB {
				return -v, true
			}
		}
	}
	return 0, false
}

func evalConstString(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return evalConstString(e.X)
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, err := strconv.Unquote(e.Value)
			return s, err == nil
		}
	}
	return "", false
}

// TestFuncSummary exports testFuncSummary for cross-package test compatibility shims.
type TestFuncSummary = testFuncSummary

// AnalyzedTestFile describes parsed before/after tests for one file.
type AnalyzedTestFile struct {
	Path        string
	Lang        FileLang
	BeforeTests map[string]TestFuncSummary
	AfterTests  map[string]TestFuncSummary
}

// CompareAnalyzedTestFiles compares before/after test inventories across files.
func CompareAnalyzedTestFiles(files []AnalyzedTestFile) []TestWeakeningFinding {
	internal := make([]analyzedTestFile, len(files))
	for i, f := range files {
		internal[i] = analyzedTestFile{
			path:        f.Path,
			lang:        f.Lang,
			beforeTests: f.BeforeTests,
			afterTests:  f.AfterTests,
		}
	}
	return compareAnalyzedTestFiles(internal)
}
