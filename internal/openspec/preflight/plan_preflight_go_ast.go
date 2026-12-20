package preflight

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

type goStructDecl struct {
	name, bodyType                 string
	exported, hasFields            bool
	jsonFields, requiredJSONFields []string
}

type goFileSummary struct {
	relPath, pkgName         string
	structs                  []goStructDecl
	structByName             map[string]goStructDecl
	domainConsts, funcDecls  []string
	usedTypes                []string
	usedIdents, calledFuncs  map[string]bool
	humaBodies               map[string]bool
	registersAPI, registersH bool
}

func (ctx *depAnalysisCtx) parseGoFile(relPath string) *goFileSummary {
	if cached, ok := ctx.goCache[relPath]; ok {
		return cached
	}
	raw := ctx.readFileCapped(relPath, maxDepFileReadBytes)
	file, err := parser.ParseFile(token.NewFileSet(), relPath, raw, 0)
	if len(raw) == 0 || err != nil {
		ctx.goCache[relPath] = nil
		return nil
	}
	summary := &goFileSummary{
		relPath: relPath, pkgName: file.Name.Name,
		structByName: make(map[string]goStructDecl), usedIdents: make(map[string]bool),
		calledFuncs: make(map[string]bool), humaBodies: make(map[string]bool),
	}
	declaredTypes := make(map[string]bool)
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			collectGenDeclSummary(d, summary, declaredTypes)
		case *ast.FuncDecl:
			if d.Name != nil && len(d.Name.Name) >= 6 && d.Name.Name != "init" && d.Name.Name != "main" {
				summary.funcDecls = append(summary.funcDecls, d.Name.Name)
			}
		}
	}
	usedTypeSet := make(map[string]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.Ident:
			if len(node.Name) >= 3 {
				summary.usedIdents[node.Name] = true
			}
		case *ast.CallExpr:
			recordCallSummary(node, summary)
		case *ast.CompositeLit:
			if id, ok := node.Type.(*ast.Ident); ok && !declaredTypes[id.Name] && !isGoBuiltinIdent(id.Name) {
				usedTypeSet[id.Name] = true
			}
		case *ast.Field:
			collectTypeIdent(node.Type, declaredTypes, usedTypeSet)
		case *ast.ValueSpec:
			collectTypeIdent(node.Type, declaredTypes, usedTypeSet)
		}
		return true
	})
	for name := range usedTypeSet {
		summary.usedTypes = append(summary.usedTypes, name)
	}
	slices.Sort(summary.usedTypes)
	ctx.goCache[relPath] = summary
	return summary
}

func collectGenDeclSummary(d *ast.GenDecl, summary *goFileSummary, declaredTypes map[string]bool) {
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.TypeSpec:
			if s.Name == nil {
				continue
			}
			declaredTypes[s.Name.Name] = true
			if st, ok := s.Type.(*ast.StructType); ok {
				decl := extractGoStructDecl(s.Name.Name, st)
				summary.structs = append(summary.structs, decl)
				summary.structByName[decl.name] = decl
				if decl.bodyType != "" {
					summary.humaBodies[decl.bodyType] = true
				}
			}
		case *ast.ValueSpec:
			if d.Tok != token.CONST {
				continue
			}
			for _, id := range s.Names {
				if isDomainCodeConst(id.Name) {
					summary.domainConsts = append(summary.domainConsts, id.Name)
				}
			}
		}
	}
}

func extractGoStructDecl(name string, st *ast.StructType) goStructDecl {
	decl := goStructDecl{name: name, exported: ast.IsExported(name), hasFields: st.Fields != nil && len(st.Fields.List) > 0}
	if st.Fields == nil {
		return decl
	}
	for _, field := range st.Fields.List {
		if len(field.Names) == 1 && field.Names[0].Name == "Body" {
			if bodyName := unwrapNamedType(field.Type); bodyName != "" {
				decl.bodyType = bodyName
			}
		}
		if field.Tag == nil {
			continue
		}
		tag := reflect.StructTag(strings.Trim(field.Tag.Value, "`"))
		parts := strings.Split(tag.Get("json"), ",")
		fieldKey := strings.TrimSpace(parts[0])
		if fieldKey == "" || fieldKey == "-" {
			continue
		}
		decl.jsonFields = append(decl.jsonFields, fieldKey)
		if !slices.Contains(parts[1:], "omitempty") && !strings.EqualFold(tag.Get("required"), "false") {
			decl.requiredJSONFields = append(decl.requiredJSONFields, fieldKey)
		}
	}
	return decl
}

func recordCallSummary(call *ast.CallExpr, summary *goFileSummary) {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		summary.calledFuncs[fn.Name] = true
		if fn.Name == "RegisterFeatureAPI" {
			summary.registersAPI, summary.registersH = true, true
		} else if fn.Name == "RegisterFeatureMux" || fn.Name == "RegisterRouteACL" {
			summary.registersAPI = true
		}
	case *ast.SelectorExpr:
		summary.calledFuncs[fn.Sel.Name] = true
		if pkg, ok := fn.X.(*ast.Ident); ok && pkg.Name == "huma" && fn.Sel.Name == "Register" {
			summary.registersAPI, summary.registersH = true, true
		}
		if fn.Sel.Name == "HandleFunc" || fn.Sel.Name == "Handle" {
			summary.registersAPI = true
		}
	}
}

func collectTypeIdent(expr ast.Expr, declared map[string]bool, out map[string]bool) {
	switch t := expr.(type) {
	case *ast.Ident:
		if len(t.Name) >= 4 && !declared[t.Name] && !isGoBuiltinIdent(t.Name) {
			out[t.Name] = true
		}
	case *ast.StarExpr:
		collectTypeIdent(t.X, declared, out)
	case *ast.ArrayType:
		collectTypeIdent(t.Elt, declared, out)
	case *ast.MapType:
		collectTypeIdent(t.Key, declared, out)
		collectTypeIdent(t.Value, declared, out)
	}
}

func unwrapNamedType(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		if !isGoBuiltinIdent(t.Name) {
			return t.Name
		}
	case *ast.StarExpr:
		return unwrapNamedType(t.X)
	case *ast.ArrayType:
		return unwrapNamedType(t.Elt)
	}
	return ""
}

func (ctx *depAnalysisCtx) readFileCapped(relPath string, capBytes int64) []byte {
	if cached, ok := ctx.fileBytes[relPath]; ok {
		return cached
	}
	f, err := os.Open(filepath.Join(ctx.repoDir, filepath.FromSlash(relPath)))
	if err != nil {
		ctx.fileBytes[relPath] = nil
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, capBytes))
	if err != nil {
		data = nil
	}
	ctx.fileBytes[relPath] = data
	return data
}

func (ctx *depAnalysisCtx) hasFile(rel string) bool { _, ok := ctx.idx.files[rel]; return ok }
func (ctx *depAnalysisCtx) hasDir(rel string) bool  { _, ok := ctx.idx.dirs[rel]; return ok }
