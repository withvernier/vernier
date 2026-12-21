package reflexion

import (
	"cmp"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"vernier/internal/openspec/core"
)

func (t *requestTracer) analyzeGo(arch core.Architecture, goFiles []string, pre *ReflexionReport, matched map[string]bool) error {
	mod, err := ReadGoModuleFS(t.fsys)
	if err != nil {
		return err
	}
	t.loadGoFiles()
	fileKeys := slices.Sorted(maps.Keys(t.files))
	for _, rel := range fileKeys {
		pf := t.files[rel]
		t.indexGoFileImports(rel, mod, pf, slices.Contains(goFiles, rel))
		t.indexGoFileTypes(pf)
	}
	for _, rel := range goFiles {
		if pf := t.files[rel]; pf != nil {
			t.traceChangedFile(rel, pf)
		}
	}
	for _, rel := range fileKeys {
		if isCh := slices.Contains(goFiles, rel); isCh || len(t.neededOwners) > 0 {
			t.scanDIFile(rel, t.files[rel], isCh)
		}
	}
	t.bindSymbols()
	t.appendReflexion(arch, pre, matched, goFiles)
	return nil
}

func (t *requestTracer) loadGoFiles() {
	_ = fs.WalkDir(t.fsys, ".", func(cur string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.IsDir() {
			if cur != "." && skipTraceDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		rel := normalizeRelPath(cur)
		if !isProdGoFile(rel) {
			return nil
		}
		t.parseGoFile(rel)
		return nil
	})
}

func (t *requestTracer) parseGoFile(rel string) {
	data, err := fs.ReadFile(t.fsys, rel)
	if err != nil {
		return
	}
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, rel, string(data), parser.SkipObjectResolution)
	if err != nil {
		return
	}
	pkgDir := strings.TrimPrefix(path.Dir(rel), ".")
	t.pkgNames[pkgDir] = cmp.Or(af.Name.Name, t.pkgNames[pkgDir])
	t.files[rel] = &parsedGoFile{pkgDir, fset, af, map[string]string{}}
}

func (t *requestTracer) indexGoFileImports(rel, mod string, pf *parsedGoFile, isChanged bool) {
	if mod == "" {
		return
	}
	comp := MatchComponentPrefix(t.prefixes, rel)
	prefix := mod + "/"
	for _, imp := range pf.astFile.Imports {
		impPath := strings.Trim(imp.Path.Value, "\"`")
		if !strings.HasPrefix(impPath, prefix) {
			continue
		}
		target := strings.TrimPrefix(impPath, prefix)
		registerGoImportAlias(pf.imports, imp.Name, target, t.pkgNames[target])
		if isChanged {
			t.report.Resolutions = append(t.report.Resolutions, TraceResolution{
				Kind:          TraceResolutionImport,
				File:          rel,
				ImportPath:    impPath,
				FromComponent: comp,
				ToComponent:   MatchComponentPrefix(t.prefixes, target),
				Detail:        "разрешение импорта (не доказывает вызов)",
			})
		}
	}
}

func registerGoImportAlias(imports map[string]string, name *ast.Ident, target, pkgName string) {
	if name == nil {
		imports[cmp.Or(pkgName, path.Base(target))] = target
		return
	}
	if name.Name != "_" && name.Name != "." {
		imports[name.Name] = target
	}
}

func (t *requestTracer) indexGoFileTypes(pf *parsedGoFile) {
	ast.Inspect(pf.astFile, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		tk := goTypeKey{pf.pkgDir, ts.Name.Name}
		switch typ := ts.Type.(type) {
		case *ast.InterfaceType:
			t.indexInterfaceMethods(tk, typ)
		case *ast.StructType:
			t.indexStructFields(tk, pf, typ)
		}
		return true
	})
}

func (t *requestTracer) indexInterfaceMethods(tk goTypeKey, it *ast.InterfaceType) {
	methods := map[string]bool{}
	for _, f := range it.Methods.List {
		for _, nm := range f.Names {
			methods[nm.Name] = true
		}
	}
	t.interfaces[tk] = methods
}

func (t *requestTracer) indexStructFields(tk goTypeKey, pf *parsedGoFile, st *ast.StructType) {
	fields := map[string]goTypeKey{}
	for _, f := range st.Fields.List {
		fk, _ := resolveTypeKey(f.Type, pf.pkgDir, pf.imports)
		if len(f.Names) == 0 && fk.name != "" {
			fields[fk.name] = fk
		}
		for _, nm := range f.Names {
			fields[nm.Name] = fk
		}
	}
	t.fields[tk] = fields
}

func resolveTypeKey(expr ast.Expr, filePkg string, imports map[string]string) (goTypeKey, bool) {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return resolveTypeKey(e.X, filePkg, imports)
	case *ast.IndexExpr:
		return resolveTypeKey(e.X, filePkg, imports)
	case *ast.InterfaceType:
		return goTypeKey{"", "interface"}, true
	case *ast.Ident:
		return goTypeKey{filePkg, e.Name}, !builtinTypes[e.Name]
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok && imports[id.Name] != "" {
			return goTypeKey{imports[id.Name], e.Sel.Name}, true
		}
	}
	return goTypeKey{}, false
}

func eachVar(n ast.Node, fn func(name string, typ, rhs ast.Expr)) {
	if s, ok := n.(*ast.AssignStmt); ok {
		for i, lhs := range s.Lhs {
			if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" && i < len(s.Rhs) {
				fn(id.Name, nil, s.Rhs[i])
			}
		}
	} else if vs, ok := n.(*ast.ValueSpec); ok {
		for i, nm := range vs.Names {
			if nm.Name != "_" && i < len(vs.Values) {
				fn(nm.Name, vs.Type, vs.Values[i])
			} else if nm.Name != "_" {
				fn(nm.Name, vs.Type, nil)
			}
		}
	}
}

func (t *requestTracer) displayType(tk goTypeKey, fromPkg string) string {
	if tk.pkg == "" || tk.pkg == fromPkg {
		return cmp.Or(tk.name, "interface")
	}
	return cmp.Or(t.pkgNames[tk.pkg], path.Base(tk.pkg)) + "." + tk.name
}

func seedScope(pf *parsedGoFile, scope map[string]varBind, fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for _, f := range fl.List {
		tk, ok := resolveTypeKey(f.Type, pf.pkgDir, pf.imports)
		if !ok {
			continue
		}
		for _, nm := range f.Names {
			scope[nm.Name] = varBind{typ: tk}
		}
	}
}

func (t *requestTracer) traceChangedFile(rel string, pf *parsedGoFile) {
	for _, decl := range pf.astFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		scope := map[string]varBind{}
		seedScope(pf, scope, fn.Recv)
		seedScope(pf, scope, fn.Type.Params)
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			t.bindScopeVars(pf, n, scope)
			switch node := n.(type) {
			case *ast.FuncLit:
				seedScope(pf, scope, node.Type.Params)
			case *ast.CallExpr:
				t.recordCallSymbol(rel, pf, node, scope)
			}
			return true
		})
	}
}

func (t *requestTracer) bindScopeVars(pf *parsedGoFile, n ast.Node, scope map[string]varBind) {
	eachVar(n, func(name string, typ, rhs ast.Expr) {
		if tk, ok := resolveTypeKey(typ, pf.pkgDir, pf.imports); ok {
			scope[name] = varBind{typ: tk}
		} else if b, ok := t.resolveExpr(pf, rhs, scope); ok {
			scope[name] = b
		}
	})
}

func (t *requestTracer) recordCallSymbol(rel string, pf *parsedGoFile, call *ast.CallExpr, scope map[string]varBind) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	b, ok := t.resolveExpr(pf, sel.X, scope)
	if !ok {
		return
	}
	ik, okKey, field := b.typ, b.owner, b.field
	for fname, ft := range t.fields[b.typ] {
		if fname == ft.name && t.interfaces[ft][sel.Sel.Name] {
			ik, okKey, field = ft, b.typ, fname
		}
	}
	if t.interfaces[ik] == nil {
		return
	}
	t.report.CodeSymbols = append(t.report.CodeSymbols, TraceCodeSymbol{
		Kind:      TraceEvidenceCodeSymbol,
		File:      rel,
		Line:      pf.fset.Position(call.Pos()).Line,
		OwnerType: okKey.name,
		Field:     field,
		Symbol:    t.displayType(ik, pf.pkgDir) + "." + sel.Sel.Name,
		ownerPkg:  okKey.pkg,
	})
	if okKey.name != "" {
		t.neededOwners[okKey] = true
	}
}

func (t *requestTracer) resolveExpr(pf *parsedGoFile, expr ast.Expr, scope map[string]varBind) (varBind, bool) {
	if u, ok := expr.(*ast.UnaryExpr); ok && u.Op == token.AND {
		expr = u.X
	}
	switch e := expr.(type) {
	case *ast.Ident:
		return scope[e.Name], scope[e.Name].typ.name != ""
	case *ast.SelectorExpr:
		if base, ok := t.resolveExpr(pf, e.X, scope); ok && t.fields[base.typ][e.Sel.Name].name != "" {
			return varBind{t.fields[base.typ][e.Sel.Name], base.typ, e.Sel.Name}, true
		}
	case *ast.CompositeLit:
		tk, ok := resolveTypeKey(e.Type, pf.pkgDir, pf.imports)
		return varBind{typ: tk}, ok
	}
	return varBind{}, false
}

func (t *requestTracer) scanDIFile(rel string, pf *parsedGoFile, isChanged bool) {
	for _, decl := range pf.astFile.Decls {
		locals := map[string]diValInfo{}
		ast.Inspect(decl, func(n ast.Node) bool {
			t.recordDILocal(pf, n, locals)
			if lit, ok := n.(*ast.CompositeLit); ok {
				t.recordDICompositeLit(rel, pf, lit, isChanged, locals)
			}
			return true
		})
	}
}

func (t *requestTracer) recordDILocal(pf *parsedGoFile, n ast.Node, locals map[string]diValInfo) {
	eachVar(n, func(name string, typ, rhs ast.Expr) {
		if info, ok := t.classifyDIValue(pf, rhs, locals); ok {
			locals[name] = info
			return
		}
		if lit, ok := rhs.(*ast.CompositeLit); ok {
			typ = lit.Type
		}
		if tk, ok := resolveTypeKey(typ, pf.pkgDir, pf.imports); ok && t.interfaces[tk] == nil {
			locals["&"+name] = diValInfo{"concrete_pointer", "*" + t.displayType(tk, pf.pkgDir), tk.pkg}
		}
	})
}

func (t *requestTracer) recordDICompositeLit(rel string, pf *parsedGoFile, lit *ast.CompositeLit, isChanged bool, locals map[string]diValInfo) {
	tk, ok := resolveTypeKey(lit.Type, pf.pkgDir, pf.imports)
	if !ok || (!isChanged && !t.neededOwners[tk]) {
		return
	}
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		id, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		info, ok := t.classifyDIValue(pf, kv.Value, locals)
		if !ok || (t.fields[tk] != nil && t.interfaces[t.fields[tk][id.Name]] == nil) {
			continue
		}
		t.report.DIWirings = append(t.report.DIWirings, TraceDIWiring{
			Kind:           TraceEvidenceDIWiring,
			File:           rel,
			Line:           pf.fset.Position(elt.Pos()).Line,
			TargetType:     tk.name,
			Field:          id.Name,
			BindingKind:    info.kind,
			Implementation: info.label,
			ImplComponent:  MatchComponentPrefix(t.prefixes, info.pkg),
			targetPkg:      tk.pkg,
		})
	}
}

func (t *requestTracer) classifyDIValue(pf *parsedGoFile, expr ast.Expr, locals map[string]diValInfo) (diValInfo, bool) {
	var ptrExpr ast.Expr
	switch e := expr.(type) {
	case *ast.Ident:
		return locals[e.Name], e.Name != "nil" && locals[e.Name].kind != ""
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			if lit, ok := e.X.(*ast.CompositeLit); ok {
				ptrExpr = lit.Type
			} else if id, ok := e.X.(*ast.Ident); ok {
				return locals["&"+id.Name], locals["&"+id.Name].kind != ""
			}
		}
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "new" && len(e.Args) == 1 {
			ptrExpr = e.Args[0]
		} else if fk, ok := resolveTypeKey(e.Fun, pf.pkgDir, pf.imports); ok && (strings.HasPrefix(fk.name, "New") || (strings.HasPrefix(fk.name, "new") && fk.name != "new")) {
			return diValInfo{"constructor", t.displayType(fk, pf.pkgDir), fk.pkg}, true
		}
	}
	if tk, ok := resolveTypeKey(ptrExpr, pf.pkgDir, pf.imports); ptrExpr != nil && ok && t.interfaces[tk] == nil {
		return diValInfo{"concrete_pointer", "*" + t.displayType(tk, pf.pkgDir), tk.pkg}, true
	}
	return diValInfo{}, false
}
