package testguard

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AnalyzeGoTestSource parses one Go test file and extracts its test summaries.
func AnalyzeGoTestSource(filename string, src []byte) (map[string]TestFuncSummary, error) {
	return analyzeGoTestSource(filename, src)
}

type testingImport struct {
	aliases   map[string]bool
	dotImport bool
}

func parseTestingImport(file *ast.File) testingImport {
	ti := testingImport{aliases: map[string]bool{}}
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != "testing" {
			continue
		}
		if imp.Name == nil {
			ti.aliases["testing"] = true
			continue
		}
		switch imp.Name.Name {
		case "_":
		case ".":
			ti.dotImport = true
		default:
			ti.aliases[imp.Name.Name] = true
		}
	}
	return ti
}

func (ti testingImport) isTestingT(expr ast.Expr) bool {
	star, ok := expr.(*ast.StarExpr)
	if !ok {
		return false
	}
	return ti.isNamedType(star.X, "T")
}

func (ti testingImport) isTestingTB(expr ast.Expr) bool {
	return ti.isNamedType(expr, "TB")
}

func (ti testingImport) isTestingParam(expr ast.Expr) bool {
	return ti.isTestingT(expr) || ti.isTestingTB(expr)
}

func (ti testingImport) isNamedType(expr ast.Expr, name string) bool {
	switch x := expr.(type) {
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		return ok && ti.aliases[id.Name] && x.Sel.Name == name
	case *ast.Ident:
		return ti.dotImport && x.Name == name
	default:
		return false
	}
}

func isGoTestName(name string) bool {
	if !strings.HasPrefix(name, "Test") {
		return false
	}
	if len(name) == 4 {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[4:])
	return !unicode.IsLower(r)
}

func isExecutableGoTest(fn testFuncSummary) bool {
	return isGoTestName(fn.name) && fn.moveBody.pkg != ""
}

func isTopLevelTestFunc(fn *ast.FuncDecl, ti testingImport) bool {
	if fn.Recv != nil || !isGoTestName(fn.Name.Name) {
		return false
	}
	if fn.Type.TypeParams != nil && len(fn.Type.TypeParams.List) > 0 {
		return false
	}
	if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
		return false
	}
	if fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	field := fn.Type.Params.List[0]
	if len(field.Names) > 1 {
		return false
	}
	return ti.isTestingT(field.Type)
}

func isLocalHelperFunc(fn *ast.FuncDecl, ti testingImport) bool {
	if fn.Recv != nil || fn.Body == nil || isTopLevelTestFunc(fn, ti) {
		return false
	}
	if fn.Type.Params == nil {
		return false
	}
	for _, field := range fn.Type.Params.List {
		if ti.isTestingParam(field.Type) {
			return true
		}
	}
	return false
}

type scopeStack struct {
	scopes []map[string]bool
}

func (s *scopeStack) push() {
	s.scopes = append(s.scopes, map[string]bool{})
}

func (s *scopeStack) pop() {
	s.scopes = s.scopes[:len(s.scopes)-1]
}

func (s *scopeStack) set(name string, isTesting bool) {
	if name == "" || name == "_" || len(s.scopes) == 0 {
		return
	}
	s.scopes[len(s.scopes)-1][name] = isTesting
}

func (s *scopeStack) isTestingVar(name string) bool {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if v, ok := s.scopes[i][name]; ok {
			return v
		}
	}
	return false
}

func (s *scopeStack) isDeclared(name string) bool {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if _, ok := s.scopes[i][name]; ok {
			return true
		}
	}
	return false
}

func (s *scopeStack) bindParams(params *ast.FieldList, ti testingImport) {
	if params == nil {
		return
	}
	for _, field := range params.List {
		isT := ti.isTestingParam(field.Type)
		for _, ident := range field.Names {
			s.set(ident.Name, isT)
		}
	}
}

func analyzeGoTestSource(filename string, src []byte) (map[string]testFuncSummary, error) {
	result := map[string]testFuncSummary{}
	if len(strings.TrimSpace(string(src))) == 0 {
		return result, nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, fmt.Errorf("не удалось разобрать Go-файл %q: %w", filename, err)
	}
	ti := parseTestingImport(file)

	// Pass 1: collect direct assertion/skip counts for local same-file helpers (1-level depth).
	helpers := map[string]helperSummary{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !isLocalHelperFunc(fn, ti) {
			continue
		}
		count, skips := inspectFuncBody(fset, ti, fn.Type.Params, fn.Body, fn.Name.Name, nil)
		if count > 0 || len(skips) > 0 {
			helpers[fn.Name.Name] = helperSummary{assertions: count, skips: len(skips)}
		}
	}

	// Pass 2: summarize every top-level Test* function and local testing helper using 1-level helper resolution.
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		isTopLevel := isTopLevelTestFunc(fn, ti)
		if !isTopLevel && !isLocalHelperFunc(fn, ti) {
			continue
		}
		count, skips := inspectFuncBody(fset, ti, fn.Type.Params, fn.Body, fn.Name.Name, helpers)
		summary := testFuncSummary{
			name:       fn.Name.Name,
			line:       fset.Position(fn.Pos()).Line,
			assertions: count,
			skipLines:  skips,
			bodyHash:   hashGoFuncBody(fset, fn.Body, src),
		}
		if isTopLevel {
			summary.moveBody = summarizeGoMove(fset, file.Name.Name, fn.Body, src)
			if summary.moveBody.pkg == "" {
				summary.moveBody.pkg = file.Name.Name
			}
		}
		result[fn.Name.Name] = summary
	}
	return result, nil
}

func hashGoFuncBody(fset *token.FileSet, body *ast.BlockStmt, src []byte) string {
	if fset == nil || body == nil || !body.Pos().IsValid() || !body.End().IsValid() {
		return ""
	}
	tf := fset.File(body.Pos())
	if tf == nil {
		return ""
	}
	start := tf.Offset(body.Pos())
	end := tf.Offset(body.End())
	if start < 0 || end > len(src) || start >= end {
		return ""
	}
	bodySrc := src[start:end]
	scanFset := token.NewFileSet()
	scanFile := scanFset.AddFile("", scanFset.Base(), len(bodySrc))
	var s scanner.Scanner
	s.Init(scanFile, bodySrc, nil, 0)

	h := sha256.New()
	count := 0
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.COMMENT || tok == token.SEMICOLON {
			continue
		}
		count++
		_, _ = h.Write([]byte(tok.String()))
		_, _ = h.Write([]byte{0})
		if lit != "" {
			_, _ = h.Write([]byte(lit))
		}
		_, _ = h.Write([]byte{0x1f})
	}
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
