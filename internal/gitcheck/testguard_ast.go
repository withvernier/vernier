package gitcheck

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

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

type funcBodyInspector struct {
	fset       *token.FileSet
	ti         testingImport
	selfName   string
	helpers    map[string]helperSummary
	stack      scopeStack
	assertions int
	skipLines  []int
}

func inspectFuncBody(fset *token.FileSet, ti testingImport, params *ast.FieldList, body *ast.BlockStmt, selfName string, helpers map[string]helperSummary) (int, []int) {
	if body == nil {
		return 0, nil
	}
	insp := &funcBodyInspector{
		fset:     fset,
		ti:       ti,
		selfName: selfName,
		helpers:  helpers,
	}
	insp.stack.push()
	insp.stack.bindParams(params, ti)
	insp.walk(body)
	insp.stack.pop()
	slices.Sort(insp.skipLines)
	return insp.assertions, insp.skipLines
}

func (insp *funcBodyInspector) walk(node ast.Node) {
	if node == nil {
		return
	}
	switch n := node.(type) {
	case *ast.BlockStmt:
		insp.stack.push()
		for _, stmt := range n.List {
			insp.walk(stmt)
			if insp.isUnconditionalTerminator(stmt) {
				break
			}
		}
		insp.stack.pop()
		return
	case *ast.FuncLit:
		// Uninvoked closures must not be counted as executed assertions.
		return
	case *ast.IfStmt:
		insp.walkIf(n)
		return
	case *ast.ForStmt:
		insp.walkFor(n)
		return
	case *ast.SwitchStmt:
		insp.walkScoped(n.Init, n.Tag, n.Body)
		return
	case *ast.TypeSwitchStmt:
		insp.walkScoped(n.Init, n.Assign, n.Body)
		return
	case *ast.AssignStmt:
		insp.walkAssign(n)
		return
	case *ast.ValueSpec:
		for _, v := range n.Values {
			insp.walk(v)
		}
		for _, id := range n.Names {
			insp.stack.set(id.Name, false)
		}
		return
	case *ast.RangeStmt:
		insp.walkRange(n)
		return
	case *ast.CallExpr:
		insp.inspectCall(n)
		if fl := unwrapFuncLit(n.Fun); fl != nil {
			insp.walkFuncLit(fl)
		} else {
			insp.walk(n.Fun)
		}
		testingCB := insp.isTestingCallbackCall(n)
		for _, arg := range n.Args {
			if fl := unwrapFuncLit(arg); fl != nil {
				if testingCB {
					insp.walkFuncLit(fl)
				}
				continue
			}
			insp.walk(arg)
		}
		return
	}
	insp.walkChildren(node)
}

func (insp *funcBodyInspector) walkFuncLit(fl *ast.FuncLit) {
	insp.stack.push()
	insp.stack.bindParams(fl.Type.Params, insp.ti)
	insp.walk(fl.Body)
	insp.stack.pop()
}

func (insp *funcBodyInspector) walkIf(n *ast.IfStmt) {
	insp.stack.push()
	insp.walk(n.Init)
	insp.walk(n.Cond)
	if v, ok := evalConstBool(n.Cond); ok {
		if v {
			insp.walk(n.Body)
		} else {
			insp.walk(n.Else)
		}
	} else {
		insp.walk(n.Body)
		insp.walk(n.Else)
	}
	insp.stack.pop()
}

func (insp *funcBodyInspector) walkFor(n *ast.ForStmt) {
	insp.stack.push()
	insp.walk(n.Init)
	insp.walk(n.Cond)
	if n.Cond == nil {
		insp.walk(n.Post)
		insp.walk(n.Body)
	} else if v, ok := evalConstBool(n.Cond); !ok || v {
		insp.walk(n.Post)
		insp.walk(n.Body)
	}
	insp.stack.pop()
}

func (insp *funcBodyInspector) isUnconditionalTerminator(stmt ast.Stmt) bool {
	if stmt == nil {
		return false
	}
	switch s := stmt.(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.ExprStmt:
		call, ok := s.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		id, ok := call.Fun.(*ast.Ident)
		return ok && id.Name == "panic" && !insp.stack.isDeclared("panic")
	case *ast.BlockStmt:
		for _, sub := range s.List {
			if insp.isUnconditionalTerminator(sub) {
				return true
			}
		}
		return false
	case *ast.IfStmt:
		if v, ok := evalConstBool(s.Cond); ok {
			if v {
				return insp.isUnconditionalTerminator(s.Body)
			}
			return insp.isUnconditionalTerminator(s.Else)
		}
		return s.Else != nil && insp.isUnconditionalTerminator(s.Body) && insp.isUnconditionalTerminator(s.Else)
	default:
		return false
	}
}

func (insp *funcBodyInspector) isTestingCallbackCall(n *ast.CallExpr) bool {
	sel, ok := n.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || !insp.stack.isTestingVar(id.Name) {
		return false
	}
	return sel.Sel.Name == "Run" || sel.Sel.Name == "Cleanup"
}

func unwrapFuncLit(expr ast.Expr) *ast.FuncLit {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}
		expr = p.X
	}
	fl, _ := expr.(*ast.FuncLit)
	return fl
}

func (insp *funcBodyInspector) walkScoped(nodes ...ast.Node) {
	insp.stack.push()
	for _, n := range nodes {
		insp.walk(n)
	}
	insp.stack.pop()
}

func (insp *funcBodyInspector) walkAssign(n *ast.AssignStmt) {
	for _, rhs := range n.Rhs {
		insp.walk(rhs)
	}
	if n.Tok == token.DEFINE {
		for i, lhs := range n.Lhs {
			if id, ok := lhs.(*ast.Ident); ok {
				isT := false
				if i < len(n.Rhs) {
					if rhsID, ok := n.Rhs[i].(*ast.Ident); ok && insp.stack.isTestingVar(rhsID.Name) {
						isT = true
					}
				}
				insp.stack.set(id.Name, isT)
			}
		}
	}
	for _, lhs := range n.Lhs {
		insp.walk(lhs)
	}
}

func (insp *funcBodyInspector) walkRange(n *ast.RangeStmt) {
	insp.stack.push()
	insp.walk(n.X)
	if n.Tok == token.DEFINE {
		if id, ok := n.Key.(*ast.Ident); ok {
			insp.stack.set(id.Name, false)
		}
		if id, ok := n.Value.(*ast.Ident); ok {
			insp.stack.set(id.Name, false)
		}
	}
	insp.walk(n.Body)
	insp.stack.pop()
}

func (insp *funcBodyInspector) inspectCall(n *ast.CallExpr) {
	switch fn := n.Fun.(type) {
	case *ast.SelectorExpr:
		if id, ok := fn.X.(*ast.Ident); ok {
			if insp.stack.isTestingVar(id.Name) {
				if isAssertionMethod(fn.Sel.Name) {
					insp.assertions++
				} else if isSkipMethod(fn.Sel.Name) {
					insp.skipLines = append(insp.skipLines, insp.fset.Position(n.Pos()).Line)
				}
			} else if (id.Name == "assert" || id.Name == "require") && fn.Sel.Name != "New" {
				insp.assertions++
			}
		}
	case *ast.Ident:
		if insp.helpers != nil && fn.Name != insp.selfName && !insp.stack.isDeclared(fn.Name) {
			if h, ok := insp.helpers[fn.Name]; ok {
				insp.assertions += h.assertions
				for range h.skips {
					insp.skipLines = append(insp.skipLines, insp.fset.Position(n.Pos()).Line)
				}
			}
		}
	}
}

func (insp *funcBodyInspector) walkChildren(node ast.Node) {
	ast.Inspect(node, func(child ast.Node) bool {
		if child == nil || child == node {
			return true
		}
		switch child.(type) {
		case *ast.BlockStmt, *ast.FuncLit, *ast.IfStmt, *ast.ForStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.AssignStmt, *ast.ValueSpec, *ast.RangeStmt, *ast.CallExpr:
			insp.walk(child)
			return false
		default:
			return true
		}
	})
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
		if !ok || (!isTopLevelTestFunc(fn, ti) && !isLocalHelperFunc(fn, ti)) {
			continue
		}
		count, skips := inspectFuncBody(fset, ti, fn.Type.Params, fn.Body, fn.Name.Name, helpers)
		result[fn.Name.Name] = testFuncSummary{
			name:       fn.Name.Name,
			line:       fset.Position(fn.Pos()).Line,
			assertions: count,
			skipLines:  skips,
			bodyHash:   hashGoFuncBody(fset, fn.Body, src),
			moveBody:   summarizeGoMove(fset, file.Name.Name, fn.Body, src),
		}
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
