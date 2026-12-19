package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// ADR-0031: App owns per-project state. A package variable must not keep a
// closed project reachable, even via an anonymous struct or an untyped sync.Map.
func TestDeskRootOwnership(t *testing.T) {
	entries, err := os.ReadDir("..")
	if err != nil {
		t.Fatal(err)
	}
	files := token.NewFileSet()
	count, methods := 0, 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		count++
		file, err := parser.ParseFile(files, "../"+name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		syncName := "sync"
		for _, imp := range file.Imports {
			if imp.Path.Value == "\"sync\"" && imp.Name != nil {
				syncName = imp.Name.Name
			}
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv != nil {
				recv := fn.Recv.List[0].Type
				if ptr, ok := recv.(*ast.StarExpr); ok {
					recv = ptr.X
				}
				if isIdent(recv, "App") {
					methods++
				}
			}
			vars, ok := decl.(*ast.GenDecl)
			if !ok || vars.Tok != token.VAR {
				continue
			}
			ast.Inspect(vars, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.FuncLit:
					return false
				case *ast.MapType:
					if ptr, ok := v.Key.(*ast.StarExpr); ok && isIdent(ptr.X, "App") {
						t.Errorf("%s: global map keyed by *App retains closed projects", files.Position(v.Pos()))
					}
				case *ast.SelectorExpr:
					if isIdent(v.X, syncName) && v.Sel.Name == "Map" {
						t.Errorf("%s: keep the registry on its owning service instead of a global sync.Map", files.Position(v.Pos()))
					}
				}
				return true
			})
		}
	}
	const maxRootFiles, maxAppMethods = 15, 30
	if methods > maxAppMethods {
		t.Errorf("Desk has %d App methods, budget %d. Bind behavior to the service that owns its state.", methods, maxAppMethods)
	}
	if count > maxRootFiles {
		t.Errorf("Desk has %d implementation files, budget %d. Place new service code in its domain package.", count, maxRootFiles)
	}
}

func isIdent(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}
