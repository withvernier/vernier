package reflexion

import (
	"go/ast"
	"go/token"
	"strings"
)

func (c *reflexionCollector) extractGoHTTPRoutes(rel, fromComp string, file *ast.File, ctx goHTTPContext) {
	providerPos := make(map[token.Pos]bool)
	if ctx.hasRouterPkg {
		providerPos = c.extractGoHTTPProviders(rel, fromComp, file, ctx)
	}
	c.extractGoHTTPConsumers(rel, fromComp, file, ctx, providerPos)
}

func (c *reflexionCollector) extractGoHTTPProviders(
	rel, fromComp string,
	file *ast.File,
	ctx goHTTPContext,
) map[token.Pos]bool {
	scan := goProviderScanner{
		collector: c, rel: rel, component: fromComp, ctx: ctx,
		positions: make(map[token.Pos]bool),
	}
	fileScope := goProviderFileScope(file, ctx)
	for _, decl := range file.Decls {
		scan.walk(decl, fileScope, "")
	}
	return scan.positions
}

type goProviderScanner struct {
	collector *reflexionCollector
	rel       string
	component string
	ctx       goHTTPContext
	positions map[token.Pos]bool
}

func goProviderFileScope(file *ast.File, ctx goHTTPContext) *goScopeTypes {
	scope := newGoScope(nil)
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gd.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				st, ok := s.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					continue
				}
				for _, field := range st.Fields.List {
					kind := classifyTypeExpr(field.Type, ctx)
					for _, name := range field.Names {
						scope.setField(name.Name, kind)
					}
				}
			case *ast.ValueSpec:
				seedValueSpec(scope, s, ctx)
			}
		}
	}
	return scope
}

func (s *goProviderScanner) walk(n ast.Node, scope *goScopeTypes, prefix string) {
	if n == nil {
		return
	}
	switch node := n.(type) {
	case *ast.FuncDecl:
		fnScope := newGoScope(scope)
		seedFieldList(fnScope, node.Recv, s.ctx)
		if node.Type != nil {
			seedFieldList(fnScope, node.Type.Params, s.ctx)
		}
		if node.Body != nil {
			s.walk(node.Body, fnScope, prefix)
		}
		return
	case *ast.FuncLit:
		fnScope := newGoScope(scope)
		if node.Type != nil {
			seedFieldList(fnScope, node.Type.Params, s.ctx)
		}
		if node.Body != nil {
			s.walk(node.Body, fnScope, prefix)
		}
		return
	case *ast.BlockStmt:
		blockScope := newGoScope(scope)
		for _, stmt := range node.List {
			s.walk(stmt, blockScope, prefix)
		}
		return
	case *ast.AssignStmt:
		seedAssignStmt(scope, node, s.ctx)
		// Treat an OpenAPIPath config literal as a provider position.
		if len(node.Lhs) == 1 && len(node.Rhs) == 1 {
			if sel, ok := node.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "OpenAPIPath" {
				if lit, _, ok := stringLitValue(node.Rhs[0]); ok {
					s.positions[lit.Pos()] = true
				}
			}
		}
		for _, expr := range node.Rhs {
			s.walk(expr, scope, prefix)
		}
		return
	case *ast.DeclStmt:
		if gd, ok := node.Decl.(*ast.GenDecl); ok {
			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					seedValueSpec(scope, vs, s.ctx)
					for _, v := range vs.Values {
						s.walk(v, scope, prefix)
					}
				}
			}
		}
		return
	case *ast.CompositeLit:
		if isHumaOperationType(node.Type, s.ctx.humaAlias) {
			s.recordHumaOperation(node, prefix)
		}
		for _, elt := range node.Elts {
			s.walk(elt, scope, prefix)
		}
		return
	case *ast.CallExpr:
		s.walkCall(node, scope, prefix)
		return
	}

	ast.Inspect(n, func(child ast.Node) bool {
		if child == nil || child == n {
			return true
		}
		switch child.(type) {
		case *ast.FuncDecl, *ast.FuncLit, *ast.BlockStmt, *ast.AssignStmt, *ast.DeclStmt, *ast.CompositeLit, *ast.CallExpr:
			s.walk(child, scope, prefix)
			return false
		}
		return true
	})
}

func (s *goProviderScanner) recordHumaOperation(node *ast.CompositeLit, prefix string) {
	for _, elt := range node.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok || !isIdent(kv.Key, "Path") {
			continue
		}
		lit, route, ok := stringLitValue(kv.Value)
		if !ok {
			continue
		}
		if prefix != "" && !strings.HasPrefix(route, prefix) {
			route = joinRoutePrefix(prefix, route)
		}
		s.recordRoute(lit, route)
	}
}

func (s *goProviderScanner) walkCall(node *ast.CallExpr, scope *goScopeTypes, prefix string) {
	if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
		switch sel.Sel.Name {
		case "Route":
			if s.walkChiRoute(sel, node.Args, scope, prefix) {
				return
			}
		case "Mount":
			if len(node.Args) == 2 && isRouterReceiver(sel.X, scope, s.ctx, true) && looksLikeHTTPHandler(node.Args[1]) {
				if lit, route, ok := stringLitValue(node.Args[0]); ok {
					s.positions[lit.Pos()] = true
					s.recordRoute(lit, joinRoutePrefix(prefix, route))
				}
			}
		default:
			argIdx, stripMethod := routerRouteArg(sel, node.Args, scope, s.ctx)
			if argIdx >= 0 {
				if lit, route, ok := stringLitValue(node.Args[argIdx]); ok {
					if stripMethod {
						route = stripHTTPMethodPrefix(route)
					}
					s.recordRoute(lit, joinRoutePrefix(prefix, route))
				}
			}
		}
	}
	s.walk(node.Fun, scope, prefix)
	for _, arg := range node.Args {
		s.walk(arg, scope, prefix)
	}
}

func (s *goProviderScanner) walkChiRoute(sel *ast.SelectorExpr, args []ast.Expr, scope *goScopeTypes, prefix string) bool {
	if len(args) != 2 || !isRouterReceiver(sel.X, scope, s.ctx, true) {
		return false
	}
	lit, route, ok := stringLitValue(args[0])
	fn, isFn := args[1].(*ast.FuncLit)
	if !ok || !isFn {
		return false
	}

	s.positions[lit.Pos()] = true
	fnScope := newGoScope(scope)
	if fn.Type != nil {
		seedFieldList(fnScope, fn.Type.Params, s.ctx)
		if fn.Type.Params != nil && len(fn.Type.Params.List) > 0 {
			for _, name := range fn.Type.Params.List[0].Names {
				fnScope.setVar(name.Name, varKindRouter)
			}
		}
	}
	s.walk(fn.Body, fnScope, joinRoutePrefix(prefix, route))
	return true
}

func (s *goProviderScanner) recordRoute(lit *ast.BasicLit, raw string) {
	if route := normalizeRouteTemplate(raw); route != "" {
		s.collector.recordProvider(s.component, s.rel, route)
		s.positions[lit.Pos()] = true
	}
}

func isHumaOperationType(expr ast.Expr, humaAlias string) bool {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		return t.Sel.Name == "Operation" && isIdent(t.X, humaAlias)
	case *ast.Ident:
		return t.Name == "Operation"
	default:
		return false
	}
}

func stripHTTPMethodPrefix(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 2 {
		switch fields[0] {
		case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
			return fields[1]
		}
	}
	return raw
}
