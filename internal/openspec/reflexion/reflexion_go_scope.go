package reflexion

import (
	"go/ast"
	"go/token"
	"strings"
)

type goHTTPContext struct {
	hasNetHTTP   bool
	hasChi       bool
	hasHuma      bool
	hasRouterPkg bool
	httpAlias    string
	chiAlias     string
	humaAlias    string
	sseAliases   map[string]bool
}

type varKind int

const (
	varKindUnknown varKind = iota
	varKindRouter
	varKindClient
)

type goScopeTypes struct {
	parent *goScopeTypes
	vars   map[string]varKind
	fields map[string]varKind
}

func newGoScope(parent *goScopeTypes) *goScopeTypes {
	return &goScopeTypes{parent: parent}
}

func (s *goScopeTypes) setVar(name string, k varKind) {
	if name == "" || name == "_" || k == varKindUnknown {
		return
	}
	if s.vars == nil {
		s.vars = make(map[string]varKind)
	}
	s.vars[name] = k
}

func (s *goScopeTypes) setField(name string, k varKind) {
	if name == "" || k == varKindUnknown {
		return
	}
	if s.fields == nil {
		s.fields = make(map[string]varKind)
	}
	s.fields[name] = k
}

func (s *goScopeTypes) lookupVar(name string) varKind {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.vars != nil {
			if k, ok := cur.vars[name]; ok {
				return k
			}
		}
	}
	return varKindUnknown
}

func (s *goScopeTypes) lookupField(name string) varKind {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.fields != nil {
			if k, ok := cur.fields[name]; ok {
				return k
			}
		}
	}
	return varKindUnknown
}

func seedFieldList(scope *goScopeTypes, fl *ast.FieldList, ctx goHTTPContext) {
	if fl == nil {
		return
	}
	for _, f := range fl.List {
		k := classifyTypeExpr(f.Type, ctx)
		if k == varKindUnknown {
			continue
		}
		for _, name := range f.Names {
			scope.setVar(name.Name, k)
		}
	}
}

func seedValueSpec(scope *goScopeTypes, vs *ast.ValueSpec, ctx goHTTPContext) {
	typeKind := classifyTypeExpr(vs.Type, ctx)
	for i, name := range vs.Names {
		k := typeKind
		if k == varKindUnknown && i < len(vs.Values) {
			k = classifyInitExpr(vs.Values[i], scope, ctx)
		}
		scope.setVar(name.Name, k)
	}
}

func seedAssignStmt(scope *goScopeTypes, stmt *ast.AssignStmt, ctx goHTTPContext) {
	for i, lhs := range stmt.Lhs {
		if i >= len(stmt.Rhs) {
			break
		}
		id, ok := lhs.(*ast.Ident)
		if !ok {
			continue
		}
		if k := classifyInitExpr(stmt.Rhs[i], scope, ctx); k != varKindUnknown {
			scope.setVar(id.Name, k)
		}
	}
}

func classifyTypeExpr(expr ast.Expr, ctx goHTTPContext) varKind {
	if expr == nil {
		return varKindUnknown
	}
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		name := t.Sel.Name
		if isIdent(t.X, ctx.httpAlias) {
			switch name {
			case "ServeMux":
				return varKindRouter
			case "Client":
				return varKindClient
			}
		}
		if isIdent(t.X, ctx.chiAlias) && (name == "Router" || name == "Mux") {
			return varKindRouter
		}
		if isIdent(t.X, ctx.humaAlias) && name == "API" {
			return varKindRouter
		}
		return classifyTypeName(name)
	case *ast.Ident:
		return classifyTypeName(t.Name)
	default:
		return varKindUnknown
	}
}

func classifyTypeName(name string) varKind {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "client"):
		return varKindClient
	case strings.Contains(lower, "router"), strings.Contains(lower, "mux"):
		return varKindRouter
	default:
		return varKindUnknown
	}
}

func classifyInitExpr(expr ast.Expr, scope *goScopeTypes, ctx goHTTPContext) varKind {
	if expr == nil {
		return varKindUnknown
	}
	switch e := expr.(type) {
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return classifyInitExpr(e.X, scope, ctx)
		}
	case *ast.CompositeLit:
		return classifyTypeExpr(e.Type, ctx)
	case *ast.CallExpr:
		switch fn := e.Fun.(type) {
		case *ast.SelectorExpr:
			selName := fn.Sel.Name
			if isIdent(fn.X, ctx.chiAlias) && (selName == "NewRouter" || selName == "NewMux") {
				return varKindRouter
			}
			if isIdent(fn.X, ctx.httpAlias) && selName == "NewServeMux" {
				return varKindRouter
			}
			if id, ok := fn.X.(*ast.Ident); ok && strings.HasPrefix(strings.ToLower(id.Name), "huma") && strings.HasPrefix(selName, "New") {
				return varKindRouter
			}
			if (selName == "With" || selName == "Group") && isRouterReceiver(fn.X, scope, ctx, true) {
				return varKindRouter
			}
			return classifyTypeName(selName)
		case *ast.Ident:
			return classifyTypeName(fn.Name)
		}
	}
	return varKindUnknown
}

func receiverExprKind(expr ast.Expr, scope *goScopeTypes) (varKind, string) {
	switch e := expr.(type) {
	case *ast.Ident:
		return scope.lookupVar(e.Name), e.Name
	case *ast.SelectorExpr:
		return scope.lookupField(e.Sel.Name), e.Sel.Name
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
			if sel.Sel.Name == "With" || sel.Sel.Name == "Group" {
				return receiverExprKind(sel.X, scope)
			}
			return classifyTypeName(sel.Sel.Name), sel.Sel.Name
		}
		if id, ok := e.Fun.(*ast.Ident); ok {
			return classifyTypeName(id.Name), id.Name
		}
	}
	return varKindUnknown, ""
}

func isRouterReceiver(expr ast.Expr, scope *goScopeTypes, ctx goHTTPContext, requireChiOrExplicitName bool) bool {
	kind, name := receiverExprKind(expr, scope)
	if kind == varKindClient {
		return false
	}
	if kind == varKindRouter {
		return true
	}
	lower := strings.ToLower(name)
	if strings.Contains(lower, "client") {
		return false
	}
	if strings.Contains(lower, "router") || strings.Contains(lower, "mux") {
		return true
	}
	if lower == "r" || lower == "api" || lower == "sub" {
		if !requireChiOrExplicitName {
			return ctx.hasRouterPkg
		}
		return ctx.hasChi || ctx.hasHuma
	}
	return false
}

func looksLikeHTTPHandler(expr ast.Expr) bool {
	if expr == nil {
		return false
	}
	switch e := expr.(type) {
	case *ast.FuncLit:
		return true
	case *ast.Ident:
		return e.Name != "true" && e.Name != "false"
	case *ast.SelectorExpr:
		return true
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
			switch sel.Sel.Name {
			case "NewReader", "NewBuffer", "NewBufferString", "Marshal", "MarshalIndent", "Sprintf", "Errorf":
				return false
			}
		}
		return true
	default:
		return false
	}
}

func routerRouteArg(sel *ast.SelectorExpr, args []ast.Expr, scope *goScopeTypes, ctx goHTTPContext) (int, bool) {
	argc := len(args)
	switch sel.Sel.Name {
	case "Handle", "HandleFunc":
		if argc == 2 && looksLikeHTTPHandler(args[1]) {
			if isIdent(sel.X, ctx.httpAlias) || isRouterReceiver(sel.X, scope, ctx, false) {
				return 0, true
			}
		}
	case "Get", "Post", "Put", "Delete", "Patch":
		if argc == 3 && isIdent(sel.X, ctx.humaAlias) && looksLikeHTTPHandler(args[2]) {
			return 1, false
		}
		if argc == 2 && !isIdent(sel.X, ctx.httpAlias) && looksLikeHTTPHandler(args[1]) && isRouterReceiver(sel.X, scope, ctx, true) {
			return 0, false
		}
	case "Method", "MethodFunc":
		if argc == 3 && looksLikeHTTPHandler(args[2]) && isRouterReceiver(sel.X, scope, ctx, true) {
			return 1, false
		}
	}
	return -1, false
}

func joinRoutePrefix(base, sub string) string {
	base = strings.TrimSpace(base)
	sub = strings.TrimSpace(sub)
	if base == "" || base == "/" {
		return sub
	}
	if sub == "" || sub == "/" {
		return base
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(sub, "/")
}

func isIdent(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}
