package testguard

import (
	"go/ast"
	"go/token"
	"slices"
)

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
		insp.walkCall(n)
		return
	}
	insp.walkChildren(node)
}

func (insp *funcBodyInspector) walkCall(n *ast.CallExpr) {
	insp.inspectCall(n)
	if fl := unwrapFuncLit(n.Fun); fl != nil {
		insp.walkFuncLit(fl)
	} else if fl, ok := insp.rapidMakeCheckDirectCall(n); ok {
		insp.walkRapidFuncLit(fl)
	} else {
		insp.walk(n.Fun)
	}
	if fl, ok := insp.rapidCheckCallback(n); ok {
		insp.walk(n.Args[0])
		insp.walkRapidFuncLit(fl)
		return
	}
	testingCB := insp.isTestingCallbackCall(n)
	testingRun := insp.isTestingRunCall(n)
	for _, arg := range n.Args {
		if fl := unwrapFuncLit(arg); fl != nil {
			if testingCB {
				insp.walkFuncLit(fl)
			}
			continue
		}
		if testingRun {
			if fl := insp.unwrapRapidMakeCheck(arg); fl != nil {
				insp.walkRapidFuncLit(fl)
				continue
			}
		}
		insp.walk(arg)
	}
}

func (insp *funcBodyInspector) walkFuncLit(fl *ast.FuncLit) {
	insp.stack.push()
	insp.stack.bindParams(fl.Type.Params, insp.ti)
	insp.walk(fl.Body)
	insp.stack.pop()
}

func (insp *funcBodyInspector) walkRapidFuncLit(fl *ast.FuncLit) {
	insp.stack.push()
	insp.bindRapidParams(fl.Type.Params)
	insp.walk(fl.Body)
	insp.stack.pop()
}

func (insp *funcBodyInspector) bindRapidParams(params *ast.FieldList) {
	if params == nil {
		return
	}
	for _, field := range params.List {
		isT := insp.ti.isTestingParam(field.Type) || insp.isRapidTType(field.Type)
		for _, ident := range field.Names {
			insp.stack.set(ident.Name, isT)
		}
	}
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

func (insp *funcBodyInspector) isTestingRunCall(n *ast.CallExpr) bool {
	sel, ok := n.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Run" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && insp.stack.isTestingVar(id.Name)
}

func (insp *funcBodyInspector) isTestingIdent(expr ast.Expr) bool {
	id, ok := unwrapParen(expr).(*ast.Ident)
	return ok && insp.stack.isTestingVar(id.Name)
}

func (insp *funcBodyInspector) isRapidSelector(expr ast.Expr, method string) bool {
	sel, ok := unwrapParen(expr).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != method {
		return false
	}
	id, ok := unwrapParen(sel.X).(*ast.Ident)
	return ok && id.Name == "rapid" && !insp.stack.isDeclared("rapid")
}

func (insp *funcBodyInspector) isRapidTType(expr ast.Expr) bool {
	star, ok := unwrapParen(expr).(*ast.StarExpr)
	if !ok {
		return false
	}
	return insp.isRapidSelector(star.X, "T")
}

func (insp *funcBodyInspector) isRapidCallbackLit(fl *ast.FuncLit) bool {
	if fl == nil || fl.Type == nil || fl.Type.Params == nil || len(fl.Type.Params.List) != 1 {
		return false
	}
	if fl.Type.Results != nil && len(fl.Type.Results.List) > 0 {
		return false
	}
	field := fl.Type.Params.List[0]
	if len(field.Names) > 1 {
		return false
	}
	return insp.isRapidTType(field.Type)
}

func (insp *funcBodyInspector) rapidCheckCallback(n *ast.CallExpr) (*ast.FuncLit, bool) {
	if len(n.Args) != 2 || !insp.isRapidSelector(n.Fun, "Check") || !insp.isTestingIdent(n.Args[0]) {
		return nil, false
	}
	fl := unwrapFuncLit(n.Args[1])
	if !insp.isRapidCallbackLit(fl) {
		return nil, false
	}
	return fl, true
}

func (insp *funcBodyInspector) unwrapRapidMakeCheck(expr ast.Expr) *ast.FuncLit {
	call, ok := unwrapParen(expr).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !insp.isRapidSelector(call.Fun, "MakeCheck") {
		return nil
	}
	fl := unwrapFuncLit(call.Args[0])
	if !insp.isRapidCallbackLit(fl) {
		return nil
	}
	return fl
}

func (insp *funcBodyInspector) rapidMakeCheckDirectCall(n *ast.CallExpr) (*ast.FuncLit, bool) {
	if len(n.Args) != 1 || !insp.isTestingIdent(n.Args[0]) {
		return nil, false
	}
	fl := insp.unwrapRapidMakeCheck(n.Fun)
	return fl, fl != nil
}

func unwrapParen(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

func unwrapFuncLit(expr ast.Expr) *ast.FuncLit {
	fl, _ := unwrapParen(expr).(*ast.FuncLit)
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
