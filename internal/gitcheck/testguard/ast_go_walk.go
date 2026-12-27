package testguard

import (
	"go/ast"
	"go/token"
	"slices"
)

type envVarStack struct {
	scopes []map[string]bool
}

func (s *envVarStack) push() {
	s.scopes = append(s.scopes, map[string]bool{})
}

func (s *envVarStack) pop() {
	s.scopes = s.scopes[:len(s.scopes)-1]
}

func (s *envVarStack) set(name string, isEnv bool) {
	if name == "" || name == "_" || len(s.scopes) == 0 {
		return
	}
	s.scopes[len(s.scopes)-1][name] = isEnv
}

func (s *envVarStack) isEnvVar(name string) bool {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if v, ok := s.scopes[i][name]; ok {
			return v
		}
	}
	return false
}

type funcBodyInspector struct {
	fset       *token.FileSet
	ti         testingImport
	selfName   string
	helpers    map[string]helperSummary
	stack      scopeStack
	envVars    envVarStack
	inEnvGuard int
	assertions int
	skipLines  []int
}

func (insp *funcBodyInspector) pushScope() {
	insp.stack.push()
	insp.envVars.push()
}

func (insp *funcBodyInspector) popScope() {
	insp.stack.pop()
	insp.envVars.pop()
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
	insp.pushScope()
	insp.stack.bindParams(params, ti)
	insp.walk(body)
	insp.popScope()
	slices.Sort(insp.skipLines)
	return insp.assertions, insp.skipLines
}

func (insp *funcBodyInspector) walk(node ast.Node) {
	if node == nil {
		return
	}
	switch n := node.(type) {
	case *ast.BlockStmt:
		insp.pushScope()
		for _, stmt := range n.List {
			insp.walk(stmt)
			if insp.isUnconditionalTerminator(stmt) {
				break
			}
		}
		insp.popScope()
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
		multiEnv := len(n.Values) == 1 && len(n.Names) > 1 && insp.isEnvOrOSValueExpr(n.Values[0])
		for i, id := range n.Names {
			insp.stack.set(id.Name, false)
			isEnv := multiEnv || (i < len(n.Values) && insp.isEnvOrOSValueExpr(n.Values[i]))
			insp.envVars.set(id.Name, isEnv)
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
	insp.pushScope()
	insp.stack.bindParams(fl.Type.Params, insp.ti)
	insp.walk(fl.Body)
	insp.popScope()
}

func (insp *funcBodyInspector) walkRapidFuncLit(fl *ast.FuncLit) {
	insp.pushScope()
	insp.bindRapidParams(fl.Type.Params)
	insp.walk(fl.Body)
	insp.popScope()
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
	insp.pushScope()
	insp.walk(n.Init)
	insp.walk(n.Cond)
	if v, ok := evalConstBool(n.Cond); ok {
		if v {
			insp.walk(n.Body)
		} else {
			insp.walk(n.Else)
		}
	} else if insp.isEnvOrOSGuardExpr(n.Cond) {
		insp.inEnvGuard++
		insp.walk(n.Body)
		insp.walk(n.Else)
		insp.inEnvGuard--
	} else {
		insp.walk(n.Body)
		insp.walk(n.Else)
	}
	insp.popScope()
}

func (insp *funcBodyInspector) walkFor(n *ast.ForStmt) {
	insp.pushScope()
	insp.walk(n.Init)
	insp.walk(n.Cond)
	if n.Cond == nil {
		insp.walk(n.Post)
		insp.walk(n.Body)
	} else if v, ok := evalConstBool(n.Cond); !ok || v {
		insp.walk(n.Post)
		insp.walk(n.Body)
	}
	insp.popScope()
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
	insp.pushScope()
	for _, n := range nodes {
		insp.walk(n)
	}
	insp.popScope()
}

func (insp *funcBodyInspector) walkAssign(n *ast.AssignStmt) {
	for _, rhs := range n.Rhs {
		insp.walk(rhs)
	}
	multiEnv := len(n.Rhs) == 1 && len(n.Lhs) > 1 && insp.isEnvOrOSValueExpr(n.Rhs[0])
	if n.Tok == token.DEFINE || n.Tok == token.ASSIGN {
		for i, lhs := range n.Lhs {
			id, ok := lhs.(*ast.Ident)
			if !ok {
				continue
			}
			isEnv := multiEnv || (i < len(n.Rhs) && insp.isEnvOrOSValueExpr(n.Rhs[i]))
			insp.envVars.set(id.Name, isEnv)
			if n.Tok == token.DEFINE {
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
	insp.pushScope()
	insp.walk(n.X)
	if n.Tok == token.DEFINE {
		if id, ok := n.Key.(*ast.Ident); ok {
			insp.stack.set(id.Name, false)
			insp.envVars.set(id.Name, false)
		}
		if id, ok := n.Value.(*ast.Ident); ok {
			insp.stack.set(id.Name, false)
			insp.envVars.set(id.Name, false)
		}
	}
	insp.walk(n.Body)
	insp.popScope()
}

func (insp *funcBodyInspector) inspectCall(n *ast.CallExpr) {
	switch fn := n.Fun.(type) {
	case *ast.SelectorExpr:
		if id, ok := fn.X.(*ast.Ident); ok {
			if insp.stack.isTestingVar(id.Name) {
				if isAssertionMethod(fn.Sel.Name) {
					insp.assertions++
				} else if isSkipMethod(fn.Sel.Name) && insp.inEnvGuard == 0 {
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
				if insp.inEnvGuard == 0 {
					for range h.skips {
						insp.skipLines = append(insp.skipLines, insp.fset.Position(n.Pos()).Line)
					}
				}
			}
		}
	}
}

func (insp *funcBodyInspector) isEnvOrOSGuardExpr(expr ast.Expr) bool {
	expr = unwrapParen(expr)
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ast.UnaryExpr:
		return e.Op == token.NOT && insp.isEnvOrOSGuardExpr(e.X)
	case *ast.BinaryExpr:
		switch e.Op {
		case token.LAND:
			return insp.isEnvOrOSGuardExpr(e.X) || insp.isEnvOrOSGuardExpr(e.Y)
		case token.LOR:
			return insp.isEnvOrOSGuardExpr(e.X) && insp.isEnvOrOSGuardExpr(e.Y)
		case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
			if insp.isOSConstantTautology(e) {
				return false
			}
			return insp.isEnvOrOSValueExpr(e.X) || insp.isEnvOrOSValueExpr(e.Y)
		}
	case *ast.Ident:
		return insp.envVars.isEnvVar(e.Name)
	case *ast.CallExpr:
		return insp.isTestingShortCall(e) || insp.isStringsEnvBoolCall(e)
	}
	return false
}

func (insp *funcBodyInspector) isOSConstantTautology(e *ast.BinaryExpr) bool {
	if e.Op != token.NEQ {
		return false
	}
	if insp.isRuntimeOSOrArch(e.X) {
		if s, ok := evalConstString(e.Y); ok && s == "" {
			return true
		}
	}
	if insp.isRuntimeOSOrArch(e.Y) {
		if s, ok := evalConstString(e.X); ok && s == "" {
			return true
		}
	}
	return false
}

func (insp *funcBodyInspector) isRuntimeOSOrArch(expr ast.Expr) bool {
	sel, ok := unwrapParen(expr).(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "GOOS" && sel.Sel.Name != "GOARCH") {
		return false
	}
	id, ok := unwrapParen(sel.X).(*ast.Ident)
	return ok && id.Name == "runtime" && !insp.stack.isDeclared("runtime")
}

func (insp *funcBodyInspector) isTestingShortCall(call *ast.CallExpr) bool {
	if len(call.Args) != 0 {
		return false
	}
	sel, ok := unwrapParen(call.Fun).(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Short" {
		return false
	}
	id, ok := unwrapParen(sel.X).(*ast.Ident)
	return ok && insp.ti.aliases[id.Name] && !insp.stack.isDeclared(id.Name)
}

func (insp *funcBodyInspector) isStringsEnvBoolCall(call *ast.CallExpr) bool {
	sel, ok := unwrapParen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := unwrapParen(sel.X).(*ast.Ident)
	if !ok || id.Name != "strings" || insp.stack.isDeclared("strings") {
		return false
	}
	switch sel.Sel.Name {
	case "EqualFold", "HasPrefix", "HasSuffix", "Contains":
		for _, arg := range call.Args {
			if insp.isEnvOrOSValueExpr(arg) {
				return true
			}
		}
	}
	return false
}

func (insp *funcBodyInspector) isEnvOrOSValueExpr(expr ast.Expr) bool {
	expr = unwrapParen(expr)
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ast.Ident:
		return insp.envVars.isEnvVar(e.Name)
	case *ast.SelectorExpr:
		return insp.isRuntimeOSOrArch(e)
	case *ast.CallExpr:
		if insp.isTestingShortCall(e) {
			return true
		}
		if sel, ok := unwrapParen(e.Fun).(*ast.SelectorExpr); ok {
			id, ok := unwrapParen(sel.X).(*ast.Ident)
			if !ok || insp.stack.isDeclared(id.Name) {
				return false
			}
			switch id.Name {
			case "os":
				return sel.Sel.Name == "Getenv" || sel.Sel.Name == "LookupEnv" || sel.Sel.Name == "Geteuid" || sel.Sel.Name == "Getuid"
			case "exec":
				return sel.Sel.Name == "LookPath"
			case "strings":
				if (sel.Sel.Name == "TrimSpace" || sel.Sel.Name == "ToLower" || sel.Sel.Name == "ToUpper") && len(e.Args) == 1 {
					return insp.isEnvOrOSValueExpr(e.Args[0])
				}
			}
		}
		if id, ok := unwrapParen(e.Fun).(*ast.Ident); ok && id.Name == "len" && !insp.stack.isDeclared("len") && len(e.Args) == 1 {
			return insp.isEnvOrOSValueExpr(e.Args[0])
		}
	}
	return false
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
