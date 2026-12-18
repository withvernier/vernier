package langast

import (
	"go/ast"
	"go/token"
)

// Match receivers whose local binding exposes a concrete package type.
func goReceiverBinding(expr ast.Expr, scope *ast.Scope) string {
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if x.Obj == nil {
			return ""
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
		case *ast.TypeSpec:
			return goPackageType(x, scope)
		}
	case *ast.StarExpr:
		if ident, ok := ast.Unparen(x.X).(*ast.Ident); ok && ident.Obj != nil && ident.Obj.Kind == ast.Typ {
			return goPackageType(ident, scope)
		}
		return goReceiverBinding(x.X, scope)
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
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if x.Obj == nil || x.Obj.Kind == ast.Typ && scope.Lookup(x.Name) == x.Obj {
			return x.Name
		}
	case *ast.StarExpr:
		return goPackageType(x.X, scope)
	case *ast.IndexExpr:
		return goPackageType(x.X, scope)
	case *ast.IndexListExpr:
		return goPackageType(x.X, scope)
	}
	return ""
}
