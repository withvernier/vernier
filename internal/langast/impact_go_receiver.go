package langast

import (
	"go/ast"
	"go/token"
)

// Match receivers whose local binding exposes a concrete package type.
func goReceiverBinding(expr ast.Expr, scope *ast.Scope) string {
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if x.Obj == nil || x.Obj.Kind == ast.Typ {
			return goPackageType(x, scope)
		}
		switch decl := x.Obj.Decl.(type) {
		case *ast.Field:
			return goPackageType(decl.Type, scope)
		case *ast.ValueSpec:
			if decl.Type != nil {
				return goPackageType(decl.Type, scope)
			}
			for i, name := range decl.Names {
				if name.Obj == x.Obj && i < len(decl.Values) {
					return goReceiverLiteral(decl.Values[i], scope)
				}
			}
		case *ast.AssignStmt:
			if decl.Tok == token.DEFINE {
				for i, name := range decl.Lhs {
					if binding, ok := name.(*ast.Ident); ok && binding.Obj == x.Obj && i < len(decl.Rhs) {
						return goReceiverLiteral(decl.Rhs[i], scope)
					}
				}
			}
		}
	case *ast.StarExpr:
		return goReceiverBinding(x.X, scope)
	case *ast.IndexExpr, *ast.IndexListExpr:
		return goPackageType(x, scope)
	default:
		return goReceiverLiteral(x, scope)
	}
	return ""
}

func goReceiverLiteral(expr ast.Expr, scope *ast.Scope) string {
	switch x := ast.Unparen(expr).(type) {
	case *ast.CompositeLit:
		return goPackageType(x.Type, scope)
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return goReceiverLiteral(x.X, scope)
		}
	case *ast.CallExpr:
		if fn, ok := x.Fun.(*ast.Ident); ok && fn.Name == "new" && fn.Obj == nil && len(x.Args) == 1 {
			return goPackageType(x.Args[0], scope)
		}
	}
	return ""
}

func goPackageType(expr ast.Expr, scope *ast.Scope) string {
	var aliases map[*ast.Object]bool
	for {
		switch x := ast.Unparen(expr).(type) {
		case *ast.Ident:
			if x.Obj == nil {
				return x.Name
			}
			if x.Obj.Kind != ast.Typ || aliases[x.Obj] {
				return ""
			}
			decl, ok := x.Obj.Decl.(*ast.TypeSpec)
			if !ok || !decl.Assign.IsValid() {
				if scope.Lookup(x.Name) == x.Obj {
					return x.Name
				}
				return ""
			}
			if aliases == nil {
				aliases = make(map[*ast.Object]bool)
			}
			aliases[x.Obj] = true
			expr = decl.Type
		case *ast.StarExpr:
			expr = x.X
		case *ast.IndexExpr:
			expr = x.X
		case *ast.IndexListExpr:
			expr = x.X
		default:
			return ""
		}
	}
}
