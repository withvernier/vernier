package reflexion

import (
	"path"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

type jvmTypeIndex struct {
	fqcnToComp      map[string]string
	pkgToComps      map[string]map[string]bool
	pkgTypeToComp   map[string]map[string]string
	stringConstants map[string]string
}

func newJVMTypeIndex() *jvmTypeIndex {
	return &jvmTypeIndex{
		fqcnToComp:      make(map[string]string),
		pkgToComps:      make(map[string]map[string]bool),
		pkgTypeToComp:   make(map[string]map[string]string),
		stringConstants: make(map[string]string),
	}
}

func (idx *jvmTypeIndex) addPackage(pkg, comp string) {
	if pkg == "" || comp == "" {
		return
	}
	if idx.pkgToComps[pkg] == nil {
		idx.pkgToComps[pkg] = make(map[string]bool)
	}
	idx.pkgToComps[pkg][comp] = true
}

func (idx *jvmTypeIndex) addType(pkg, typeName, comp string, topLevel bool) {
	if typeName == "" || comp == "" {
		return
	}
	idx.addPackage(pkg, comp)
	fqcn := typeName
	if pkg != "" {
		fqcn = pkg + "." + typeName
	}
	idx.fqcnToComp[fqcn] = comp
	if topLevel && pkg != "" {
		if idx.pkgTypeToComp[pkg] == nil {
			idx.pkgTypeToComp[pkg] = make(map[string]string)
		}
		idx.pkgTypeToComp[pkg][typeName] = comp
	}
}

func (idx *jvmTypeIndex) resolveConstant(expr string) string {
	s := strings.TrimSpace(expr)
	if s == "" {
		return ""
	}
	if unq, ok := unquoteASTString(s); ok {
		return unq
	}
	if val, ok := idx.stringConstants[s]; ok {
		return val
	}
	if dot := strings.LastIndexByte(s, '.'); dot >= 0 {
		if val, ok := idx.stringConstants[s[dot+1:]]; ok {
			return val
		}
	}
	return s
}

type pyFileRecord struct {
	rel, comp string
	imports   []string
}

type ktFileRecord struct {
	rel, comp, pkg  string
	declaredTypes   map[string]bool
	imports         []javaImportDecl
	referencedTypes map[string]struct{}
}

type rsFileRecord struct {
	rel, comp, srcRoot string
	usePaths, extMods  []string
}

// --- Python ---

func (c *reflexionCollector) indexPythonFile(rel, fromComp string) {
	data, tree, grammar := c.parseSource(rel, fromComp, langast.LangPython)
	if tree == nil {
		return
	}
	defer tree.Release()
	c.registerPythonModule(rel, fromComp)

	rec := pyFileRecord{rel: rel, comp: fromComp}
	walkPythonImports(tree.RootNode(), grammar, data, path.Dir(rel), &rec.imports)
	c.pyFiles = append(c.pyFiles, rec)
}

func (c *reflexionCollector) registerPythonModule(rel, comp string) {
	noExt := strings.TrimSuffix(strings.TrimSuffix(rel, ".py"), "/__init__")
	addMod := func(p string) {
		if p = strings.Trim(p, "/"); p != "" {
			c.pyModules[strings.ReplaceAll(p, "/", ".")] = comp
		}
	}
	addMod(noExt)
	if trimmed, ok := strings.CutPrefix(noExt, "src/"); ok {
		addMod(trimmed)
	} else if idx := strings.Index(noExt, "/src/"); idx >= 0 {
		addMod(noExt[idx+len("/src/"):])
	}
	for _, cp := range c.prefixes {
		if cp.component == comp && (rel == cp.prefix || strings.HasPrefix(rel, cp.prefix+"/")) {
			base := path.Base(cp.prefix)
			if isIdentToken(base) && base != "src" {
				addMod(base)
				if rest := strings.TrimPrefix(noExt, cp.prefix+"/"); rest != noExt && rest != "" {
					addMod(base + "/" + rest)
				}
			}
			break
		}
	}
}

func walkPythonImports(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, fileDir string, out *[]string) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "import_statement":
		for i := range node.NamedChildCount() {
			ch := node.NamedChild(i)
			if ch == nil {
				continue
			}
			if ch.Type(lang) == "dotted_name" {
				if m := strings.TrimSpace(ch.Text(src)); m != "" {
					*out = append(*out, m)
				}
			} else if ch.Type(lang) == "aliased_import" {
				if m := langast.FieldText(ch, "name", lang, src); m != "" {
					*out = append(*out, m)
				}
			}
		}
		return
	case "import_from_statement":
		extractPythonFromImport(node, lang, src, fileDir, out)
		return
	}
	for i := range node.NamedChildCount() {
		walkPythonImports(node.NamedChild(i), lang, src, fileDir, out)
	}
}

func extractPythonFromImport(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, fileDir string, out *[]string) {
	modNode := node.ChildByFieldName("module_name", lang)
	if modNode == nil {
		return
	}
	baseMod := strings.TrimSpace(modNode.Text(src))
	if modNode.Type(lang) == "relative_import" {
		baseMod = resolvePythonRelativeModule(baseMod, fileDir)
	}
	if baseMod != "" {
		*out = append(*out, baseMod)
	}
	for i := range node.NamedChildCount() {
		ch := node.NamedChild(i)
		if ch == nil || ch == modNode || baseMod == "" {
			continue
		}
		name := ""
		if ch.Type(lang) == "dotted_name" {
			name = strings.TrimSpace(ch.Text(src))
		} else if ch.Type(lang) == "aliased_import" {
			name = langast.FieldText(ch, "name", lang, src)
		}
		if name != "" {
			*out = append(*out, baseMod+"."+name)
		}
	}
}

func resolvePythonRelativeModule(relText, fileDir string) string {
	dots := 0
	for dots < len(relText) && relText[dots] == '.' {
		dots++
	}
	rest := strings.TrimSpace(relText[dots:])
	dir := fileDir
	for range dots - 1 {
		dir = path.Dir(dir)
	}
	if dir == "." {
		dir = ""
	}
	if rest != "" {
		restPath := strings.ReplaceAll(rest, ".", "/")
		if dir != "" {
			dir = path.Clean(path.Join(dir, restPath))
		} else {
			dir = restPath
		}
	}
	if dir == "" || dir == "." || strings.HasPrefix(dir, "..") {
		return ""
	}
	return strings.ReplaceAll(dir, "/", ".")
}

func (c *reflexionCollector) resolvePythonPass2() {
	for _, f := range c.pyFiles {
		for _, mod := range f.imports {
			if toComp := c.matchPythonModule(mod); toComp != "" && toComp != f.comp {
				c.record(f.comp, toComp, "py_import", f.rel+" -> "+mod)
			}
		}
	}
}

func (c *reflexionCollector) matchPythonModule(mod string) string {
	if comp := c.pyModules[mod]; comp != "" {
		return comp
	}
	asPath := strings.ReplaceAll(mod, ".", "/")
	for _, cand := range []string{asPath, asPath + ".py", asPath + "/__init__.py", "src/" + asPath} {
		if comp := MatchComponentPrefix(c.prefixes, cand); comp != "" {
			return comp
		}
	}
	return ""
}

// --- Kotlin ---

func (c *reflexionCollector) indexKotlinFile(rel, fromComp string) {
	data, tree, grammar := c.parseSource(rel, fromComp, langast.LangKotlin)
	if tree == nil {
		return
	}
	defer tree.Release()

	rec := ktFileRecord{
		rel:             rel,
		comp:            fromComp,
		declaredTypes:   make(map[string]bool),
		referencedTypes: make(map[string]struct{}),
	}
	walkKotlinNode(tree.RootNode(), grammar, data, &rec, c.jvmIdx, true)
	c.ktFiles = append(c.ktFiles, rec)
}

func walkKotlinNode(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, rec *ktFileRecord, idx *jvmTypeIndex, topLevel bool) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "line_comment", "multiline_comment", "comment":
		return
	case "package_header":
		raw := strings.TrimRight(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(node.Text(src)), "package")), "; \t\r\n")
		if raw != "" {
			rec.pkg = raw
			idx.addPackage(raw, rec.comp)
		}
		return
	case "import_header":
		if imp, ok := parseKotlinImportHeader(node.Text(src)); ok {
			rec.imports = append(rec.imports, imp)
		}
		return
	case "class_declaration", "object_declaration":
		if topLevel {
			if name := langast.FirstChildTextByTypes(node, lang, src, "type_identifier", "simple_identifier", "identifier"); name != "" {
				rec.declaredTypes[name] = true
				idx.addType(rec.pkg, name, rec.comp, true)
			}
		}
		for i := range node.NamedChildCount() {
			walkKotlinNode(node.NamedChild(i), lang, src, rec, idx, false)
		}
		return
	case "type_identifier":
		if id := strings.TrimSpace(node.Text(src)); id != "" {
			rec.referencedTypes[id] = struct{}{}
		}
	case "simple_identifier", "identifier":
		if id := strings.TrimSpace(node.Text(src)); isCapitalizedIdent(id) {
			rec.referencedTypes[id] = struct{}{}
		}
	}
	for i := range node.NamedChildCount() {
		walkKotlinNode(node.NamedChild(i), lang, src, rec, idx, topLevel)
	}
}

func parseKotlinImportHeader(raw string) (javaImportDecl, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "import"))
	if before, _, ok := strings.Cut(s, " as "); ok {
		s = strings.TrimSpace(before)
	}
	s = strings.TrimRight(s, "; \t\r\n")
	if s == "" {
		return javaImportDecl{}, false
	}
	if before, ok := strings.CutSuffix(s, ".*"); ok {
		return javaImportDecl{path: strings.TrimSpace(before), isWildcard: true}, before != ""
	}
	return javaImportDecl{path: s}, true
}

func (c *reflexionCollector) resolveKotlinPass2() {
	for _, f := range c.ktFiles {
		explicitSimple := make(map[string]bool)
		for _, imp := range f.imports {
			if imp.isWildcard {
				c.resolveJVMWildcard(f.comp, f.rel, imp.path, "kt_import", f.referencedTypes)
				continue
			}
			if dot := strings.LastIndexByte(imp.path, '.'); dot >= 0 {
				explicitSimple[imp.path[dot+1:]] = true
			}
			if toComp := c.jvmIdx.fqcnToComp[imp.path]; toComp != "" && toComp != f.comp {
				c.record(f.comp, toComp, "kt_import", f.rel+" -> "+imp.path)
				continue
			}
			if dot := strings.LastIndexByte(imp.path, '.'); dot > 0 {
				if comps := c.jvmIdx.pkgToComps[imp.path[:dot]]; len(comps) == 1 {
					for toComp := range comps {
						if toComp != "" && toComp != f.comp {
							c.record(f.comp, toComp, "kt_import", f.rel+" -> "+imp.path)
						}
					}
				}
			}
		}
		c.resolveJVMSamePackage(f.comp, f.rel, f.pkg, "kt_import", f.declaredTypes, explicitSimple, f.referencedTypes)
	}
}

// --- Rust ---
