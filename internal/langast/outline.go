package langast

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// SymbolOutline describes a declared type, class, record, interface, function, or method.
type SymbolOutline struct {
	Name        string          `json:"name"`
	Qualified   string          `json:"qualified,omitempty"`
	Kind        string          `json:"kind"`
	Exported    bool            `json:"exported,omitempty"`
	Signature   string          `json:"signature,omitempty"`
	Annotations []string        `json:"annotations,omitempty"`
	StartLine   int             `json:"start_line"`
	EndLine     int             `json:"end_line"`
	Children    []SymbolOutline `json:"children,omitempty"`
}

// FileOutline holds the structured AST summary of a single source file.
type FileOutline struct {
	Path        string          `json:"path"`
	Language    Language        `json:"language"`
	Package     string          `json:"package,omitempty"`
	Lines       int             `json:"lines"`
	IsTest      bool            `json:"is_test,omitempty"`
	Imports     []string        `json:"imports,omitempty"`
	Annotations []string        `json:"annotations,omitempty"`
	Symbols     []SymbolOutline `json:"symbols"`

	parseIncomplete bool
}

var (
	javaTypeKinds = map[string]string{
		"class_declaration": "class", "interface_declaration": "interface",
		"record_declaration": "record", "enum_declaration": "enum", "annotation_type_declaration": "annotation",
	}
	tsDeclKinds = map[string]string{
		"function_declaration": "func", "generator_function_declaration": "func",
		"interface_declaration": "interface", "type_alias_declaration": "type", "enum_declaration": "enum",
	}
)

// OutlineFile parses src for filePath and extracts package, imports, annotations, and symbol tree with line ranges.
func OutlineFile(filePath string, src []byte) (FileOutline, error) {
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	lang := DetectByPath(norm)
	if lang == LangUnknown {
		return FileOutline{}, fmt.Errorf("неподдерживаемый исходный файл %q", filePath)
	}
	lines := bytes.Count(src, []byte{'\n'})
	if len(src) > 0 && src[len(src)-1] != '\n' {
		lines++
	}
	out := FileOutline{Path: norm, Language: lang, Lines: lines, IsTest: IsTestPath(norm), Symbols: []SymbolOutline{}}
	if lang == LangGo {
		if err := outlineGoFile(norm, src, &out); err != nil {
			return FileOutline{}, err
		}
		return out, nil
	}
	tree, grammar, err := parseTolerant(lang, src)
	if err != nil {
		return FileOutline{}, fmt.Errorf("%s (%q): %w", DisplayName(lang), filePath, err)
	}
	defer tree.Release()

	root := tree.RootNode()
	out.parseIncomplete = root.HasError() || root.HasErrorOrMissing()
	switch lang {
	case LangJava:
		outlineJavaRoot(root, grammar, src, &out)
	case LangTS, LangTSX, LangJS, LangJSX:
		outlineTSRoot(root, grammar, src, &out)
	case LangKotlin:
		outlineKotlinRoot(root, grammar, src, &out)
	case LangSwift:
		outlineSwiftRoot(root, grammar, src, &out)
	case LangPython:
		outlinePythonRoot(root, grammar, src, &out)
	case LangRust:
		outlineRustRoot(root, grammar, src, &out)
	}
	out.Imports = dedupeSortedStrings(out.Imports)
	out.Annotations = collectDistinctAnnotations(out.Symbols)
	return out, nil
}

// FormatOutlineText renders a compact line-numbered symbol tree suitable for LLM and terminal inspection.
func FormatOutlineText(o FileOutline) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s, %d lines)", o.Path, o.Language, o.Lines)
	if o.Package != "" {
		fmt.Fprintf(&b, " pkg=%s", o.Package)
	}
	b.WriteByte('\n')
	if len(o.Imports) > 0 {
		shown, suffix := o.Imports, ""
		if len(shown) > 12 {
			shown, suffix = shown[:12], fmt.Sprintf(" (+%d)", len(o.Imports)-12)
		}
		fmt.Fprintf(&b, "  imports: %s%s\n", strings.Join(shown, ", "), suffix)
	}
	var writeSym func(sym SymbolOutline, indent string)
	writeSym = func(sym SymbolOutline, indent string) {
		ann := ""
		if len(sym.Annotations) > 0 {
			ann = " [" + strings.Join(sym.Annotations, " ") + "]"
		}
		fmt.Fprintf(&b, "%sL%d-L%d %s%s\n", indent, sym.StartLine, sym.EndLine, cmp.Or(sym.Signature, sym.Kind+" "+sym.Name), ann)
		for _, ch := range sym.Children {
			writeSym(ch, indent+"  ")
		}
	}
	for _, s := range o.Symbols {
		writeSym(s, "  ")
	}
	return strings.TrimRight(b.String(), "\n")
}

func parseTolerant(lang Language, src []byte) (*gotreesitter.Tree, *gotreesitter.Language, error) {
	grammar, err := Grammar(lang)
	if err != nil {
		return nil, nil, err
	}
	tree, err := gotreesitter.NewParser(grammar).Parse(src)
	if err != nil {
		return nil, nil, fmt.Errorf("ошибка разбора %s: %w", DisplayName(lang), err)
	}
	if tree == nil || tree.RootNode() == nil {
		return nil, nil, fmt.Errorf("пустое AST-дерево %s", DisplayName(lang))
	}
	return tree, grammar, nil
}

func eachChild(n *gotreesitter.Node, fn func(*gotreesitter.Node)) {
	if n == nil {
		return
	}
	for i := range n.NamedChildCount() {
		if ch := n.NamedChild(i); ch != nil {
			fn(ch)
		}
	}
}

func newNodeSym(n *gotreesitter.Node, src []byte, name, qual, kind string, exported bool, anns []string) SymbolOutline {
	return SymbolOutline{Name: name, Qualified: qual, Kind: kind, Exported: exported, Signature: compactNodeHeader(n, src), Annotations: anns, StartLine: int(n.StartPoint().Row) + 1, EndLine: int(n.EndPoint().Row) + 1}
}

func outlineGoFile(filePath string, src []byte, out *FileOutline) error {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filePath, src, parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("Go (%q): %w", filePath, err)
	}
	if f.Name != nil {
		out.Package = f.Name.Name
	}
	for _, imp := range f.Imports {
		if imp != nil && imp.Path != nil {
			out.Imports = append(out.Imports, strings.Trim(imp.Path.Value, `"`))
		}
	}
	out.Imports = dedupeSortedStrings(out.Imports)

	typeIdx := make(map[string]int)
	var methods []SymbolOutline
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name == nil {
					continue
				}
				kind := "type"
				switch ts.Type.(type) {
				case *ast.StructType:
					kind = "struct"
				case *ast.InterfaceType:
					kind = "interface"
				}
				typeIdx[ts.Name.Name] = len(out.Symbols)
				out.Symbols = append(out.Symbols, SymbolOutline{Name: ts.Name.Name, Qualified: ts.Name.Name, Kind: kind, Exported: ast.IsExported(ts.Name.Name), Signature: fmt.Sprintf("type %s %s", ts.Name.Name, kind), StartLine: fset.Position(ts.Pos()).Line, EndLine: fset.Position(ts.End()).Line})
			}
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			sLine, eLine, recv := fset.Position(d.Pos()).Line, fset.Position(d.End()).Line, goReceiverTypeName(d.Recv)
			sym := SymbolOutline{Name: d.Name.Name, Qualified: qualifyPrefix(recv, d.Name.Name), Kind: "func", Exported: ast.IsExported(d.Name.Name), Signature: extractHeaderSignature(src, sLine), StartLine: sLine, EndLine: eLine}
			if recv != "" {
				sym.Kind = "method"
				methods = append(methods, sym)
			} else {
				out.Symbols = append(out.Symbols, sym)
			}
		}
	}
	for _, m := range methods {
		if recv, _, _ := strings.Cut(m.Qualified, "."); recv != "" {
			if idx, ok := typeIdx[recv]; ok {
				out.Symbols[idx].Children = append(out.Symbols[idx].Children, m)
				continue
			}
		}
		out.Symbols = append(out.Symbols, m)
	}
	return nil
}

func outlineJavaRoot(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *FileOutline) {
	eachChild(root, func(ch *gotreesitter.Node) {
		t := ch.Type(lang)
		switch {
		case t == "package_declaration":
			out.Package = firstChildTextByTypes(ch, lang, src, "scoped_identifier", "identifier")
		case t == "import_declaration":
			raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ch.Text(src)), "import"))
			raw = strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(raw, "static")), ";")
			if imp := strings.TrimSpace(raw); imp != "" {
				out.Imports = append(out.Imports, imp)
			}
		case javaTypeKinds[t] != "":
			if sym, ok := outlineJavaType(ch, lang, src, ""); ok {
				out.Symbols = append(out.Symbols, sym)
			}
		}
	})
}

func outlineJavaType(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string) (SymbolOutline, bool) {
	name := fieldText(node, "name", lang, src)
	if name == "" {
		return SymbolOutline{}, false
	}
	kind := javaTypeKinds[node.Type(lang)]
	anns, exported := extractJavaModifiers(node, lang, src)
	qual := qualifyPrefix(prefix, name)
	sym := newNodeSym(node, src, name, qual, kind, exported, anns)
	eachChild(node.ChildByFieldName("body", lang), func(m *gotreesitter.Node) {
		mt := m.Type(lang)
		if javaTypeKinds[mt] != "" {
			if nested, ok := outlineJavaType(m, lang, src, qual); ok {
				sym.Children = append(sym.Children, nested)
			}
		} else if mt == "method_declaration" || mt == "constructor_declaration" || mt == "compact_constructor_declaration" {
			if mName := fieldText(m, "name", lang, src); mName != "" {
				mAnns, mExp := extractJavaModifiers(m, lang, src)
				mKind := "method"
				if mt != "method_declaration" {
					mKind = "constructor"
				}
				sym.Children = append(sym.Children, newNodeSym(m, src, mName, qualifyPrefix(qual, mName), mKind, mExp || kind == "interface", mAnns))
			}
		}
	})
	return sym, true
}

func extractJavaModifiers(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (anns []string, exported bool) {
	eachChild(node, func(ch *gotreesitter.Node) {
		if ch.Type(lang) != "modifiers" {
			return
		}
		if modText := ch.Text(src); strings.Contains(modText, "public") || strings.Contains(modText, "protected") {
			exported = true
		}
		eachChild(ch, func(sub *gotreesitter.Node) {
			if sub.Type(lang) == "marker_annotation" || sub.Type(lang) == "annotation" {
				if a := compactOneLine(sub.Text(src), 88); a != "" {
					anns = append(anns, a)
				}
			}
		})
	})
	return anns, exported
}

func outlineTSRoot(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *FileOutline) {
	eachChild(root, func(ch *gotreesitter.Node) {
		switch ch.Type(lang) {
		case "import_statement":
			if s := strings.Trim(fieldText(ch, "source", lang, src), `"'`); s != "" {
				out.Imports = append(out.Imports, s)
			}
		case "export_statement":
			collectTSDecl(ch, lang, src, true, &out.Symbols)
		default:
			collectTSDecl(ch, lang, src, false, &out.Symbols)
		}
	})
}

func collectTSDecl(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, exported bool, out *[]SymbolOutline) {
	if node == nil {
		return
	}
	t := node.Type(lang)
	if t == "export_statement" {
		anns := collectTSDecorators(node, lang, src)
		eachChild(node, func(ch *gotreesitter.Node) {
			if ch.Type(lang) == "decorator" {
				return
			}
			before := len(*out)
			collectTSDecl(ch, lang, src, true, out)
			if len(anns) > 0 && len(*out) > before {
				(*out)[before].Annotations = append(slices.Clone(anns), (*out)[before].Annotations...)
			}
		})
		return
	}
	if kind, ok := tsDeclKinds[t]; ok {
		if name := fieldText(node, "name", lang, src); name != "" {
			*out = append(*out, newNodeSym(node, src, name, name, kind, exported, nil))
		}
		return
	}
	switch t {
	case "class_declaration", "abstract_class_declaration":
		name := fieldText(node, "name", lang, src)
		if name == "" {
			return
		}
		sym := newNodeSym(node, src, name, name, "class", exported, collectTSDecorators(node, lang, src))
		eachChild(node.ChildByFieldName("body", lang), func(m *gotreesitter.Node) {
			if m.Type(lang) == "method_definition" {
				if mName := fieldText(m, "name", lang, src); mName != "" {
					sym.Children = append(sym.Children, newNodeSym(m, src, mName, name+"."+mName, "method", exported, collectTSDecorators(m, lang, src)))
				}
			}
		})
		*out = append(*out, sym)
	case "lexical_declaration", "variable_declaration":
		eachChild(node, func(vd *gotreesitter.Node) {
			if vd.Type(lang) != "variable_declarator" {
				return
			}
			name := fieldText(vd, "name", lang, src)
			if name == "" || strings.HasPrefix(name, "{") || strings.HasPrefix(name, "[") {
				return
			}
			kind := "const"
			if val := vd.ChildByFieldName("value", lang); val != nil {
				if vt := val.Type(lang); vt == "arrow_function" || vt == "function_expression" || vt == "function" {
					kind = "func"
				}
			}
			*out = append(*out, newNodeSym(node, src, name, name, kind, exported, nil))
		})
	}
}

func collectTSDecorators(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	var anns []string
	eachChild(node, func(ch *gotreesitter.Node) {
		if ch.Type(lang) == "decorator" {
			if a := compactOneLine(ch.Text(src), 88); a != "" {
				anns = append(anns, a)
			}
		}
	})
	return anns
}

func outlineKotlinRoot(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *FileOutline) {
	eachChild(root, func(ch *gotreesitter.Node) {
		switch ch.Type(lang) {
		case "package_header":
			out.Package = firstChildTextByTypes(ch, lang, src, "identifier")
		case "import_list":
			eachChild(ch, func(ih *gotreesitter.Node) {
				if imp := strings.TrimSpace(strings.TrimPrefix(ih.Text(src), "import")); imp != "" {
					out.Imports = append(out.Imports, imp)
				}
			})
		case "class_declaration", "object_declaration":
			if name := firstChildTextByTypes(ch, lang, src, "type_identifier", "simple_identifier", "identifier"); name != "" {
				sym := newNodeSym(ch, src, name, name, "class", true, nil)
				collectNestedFuncs(ch, lang, src, name, "function_declaration", []string{"simple_identifier", "identifier"}, &sym.Children)
				out.Symbols = append(out.Symbols, sym)
			}
		case "function_declaration":
			if name := firstChildTextByTypes(ch, lang, src, "simple_identifier", "identifier"); name != "" {
				out.Symbols = append(out.Symbols, newNodeSym(ch, src, name, name, "func", true, nil))
			}
		}
	})
}

func outlineSwiftRoot(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *FileOutline) {
	eachChild(root, func(ch *gotreesitter.Node) {
		switch ch.Type(lang) {
		case "import_declaration":
			if imp := strings.TrimSpace(strings.TrimPrefix(ch.Text(src), "import")); imp != "" {
				out.Imports = append(out.Imports, imp)
			}
		case "class_declaration", "protocol_declaration":
			if name := cmp.Or(fieldText(ch, "name", lang, src), firstChildTextByTypes(ch, lang, src, "type_identifier", "user_type", "simple_identifier")); name != "" {
				hdr, kind := compactNodeHeader(ch, src), "class"
				if ch.Type(lang) == "protocol_declaration" {
					kind = "protocol"
				} else if strings.Contains(hdr, "struct ") {
					kind = "struct"
				}
				sym := newNodeSym(ch, src, name, name, kind, !strings.Contains(hdr, "private "), nil)
				collectNestedFuncs(ch, lang, src, name, "function_declaration", []string{"simple_identifier"}, &sym.Children)
				out.Symbols = append(out.Symbols, sym)
			}
		case "function_declaration":
			if name := cmp.Or(fieldText(ch, "name", lang, src), firstChildTextByTypes(ch, lang, src, "simple_identifier")); name != "" {
				out.Symbols = append(out.Symbols, newNodeSym(ch, src, name, name, "func", !strings.Contains(compactNodeHeader(ch, src), "private "), nil))
			}
		}
	})
}

func outlinePythonRoot(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *FileOutline) {
	eachChild(root, func(ch *gotreesitter.Node) {
		var anns []string
		target := ch
		if ch.Type(lang) == "decorated_definition" {
			eachChild(ch, func(sub *gotreesitter.Node) {
				if sub.Type(lang) == "decorator" {
					anns = append(anns, compactOneLine(sub.Text(src), 88))
				} else {
					target = sub
				}
			})
		}
		switch target.Type(lang) {
		case "import_statement", "import_from_statement":
			out.Imports = append(out.Imports, compactOneLine(target.Text(src), 96))
		case "class_definition", "function_definition":
			if name := fieldText(target, "name", lang, src); name != "" {
				kind := "func"
				if target.Type(lang) == "class_definition" {
					kind = "class"
				}
				sym := newNodeSym(ch, src, name, name, kind, !strings.HasPrefix(name, "_"), anns)
				sym.Signature = compactNodeHeader(target, src)
				if kind == "class" {
					collectNestedFuncs(target, lang, src, name, "function_definition", []string{"identifier"}, &sym.Children)
				}
				out.Symbols = append(out.Symbols, sym)
			}
		}
	})
}

func outlineRustRoot(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *FileOutline) {
	eachChild(root, func(ch *gotreesitter.Node) {
		switch ch.Type(lang) {
		case "use_declaration":
			if imp := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(ch.Text(src), "use")), ";")); imp != "" {
				out.Imports = append(out.Imports, imp)
			}
		case "struct_item", "enum_item", "trait_item", "function_item":
			if name := fieldText(ch, "name", lang, src); name != "" {
				kind := strings.TrimSuffix(ch.Type(lang), "_item")
				if kind == "function" {
					kind = "func"
				}
				out.Symbols = append(out.Symbols, newNodeSym(ch, src, name, name, kind, strings.HasPrefix(compactNodeHeader(ch, src), "pub "), nil))
			}
		case "impl_item":
			typeName, _, _ := strings.Cut(fieldText(ch, "type", lang, src), "<")
			if typeName = strings.TrimSpace(typeName); typeName != "" {
				sym := newNodeSym(ch, src, typeName, typeName, "impl", true, nil)
				collectNestedFuncs(ch, lang, src, typeName, "function_item", []string{"identifier"}, &sym.Children)
				out.Symbols = append(out.Symbols, sym)
			}
		}
	})
}

func collectNestedFuncs(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix, funcType string, nameTypes []string, out *[]SymbolOutline) {
	eachChild(node, func(ch *gotreesitter.Node) {
		if ch.Type(lang) == funcType {
			if name := cmp.Or(fieldText(ch, "name", lang, src), firstChildTextByTypes(ch, lang, src, nameTypes...)); name != "" {
				hdr := compactNodeHeader(ch, src)
				*out = append(*out, newNodeSym(ch, src, name, qualifyPrefix(prefix, name), "method", !strings.HasPrefix(name, "_") && !strings.Contains(hdr, "private "), nil))
			}
			return
		}
		collectNestedFuncs(ch, lang, src, prefix, funcType, nameTypes, out)
	})
}

func compactNodeHeader(node *gotreesitter.Node, src []byte) string {
	text := node.Text(src)
	if bIdx := strings.IndexByte(text, '{'); bIdx >= 0 {
		text = text[:bIdx]
	} else if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		text = text[:nl]
	}
	var kept []string
	for _, ln := range strings.Split(text, "\n") {
		if tr := strings.TrimSpace(ln); tr != "" && !strings.HasPrefix(tr, "@") && !strings.HasPrefix(tr, "#[") {
			kept = append(kept, tr)
		}
	}
	return compactOneLine(strings.Join(kept, " "), 120)
}

func extractHeaderSignature(src []byte, startLine int) string {
	lines := bytes.Split(src, []byte{'\n'})
	if startLine < 1 || startLine > len(lines) {
		return ""
	}
	ln, _, _ := strings.Cut(string(lines[startLine-1]), "{")
	return compactOneLine(ln, 120)
}

func compactOneLine(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if maxLen > 3 && len(s) > maxLen {
		return s[:maxLen-3] + "..."
	}
	return s
}

func collectDistinctAnnotations(syms []SymbolOutline) []string {
	var out []string
	var walk func([]SymbolOutline)
	walk = func(list []SymbolOutline) {
		for _, s := range list {
			for _, a := range s.Annotations {
				short, _, _ := strings.Cut(a, "(")
				out = append(out, short)
			}
			walk(s.Children)
		}
	}
	walk(syms)
	return dedupeSortedStrings(out)
}

func dedupeSortedStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	cp := slices.Clone(in)
	slices.Sort(cp)
	return slices.Compact(cp)
}

func lineSnippet(src []byte, line int) string {
	lines := bytes.Split(src, []byte{'\n'})
	if line < 1 || line > len(lines) {
		return ""
	}
	return compactOneLine(string(lines[line-1]), 140)
}

func sortedKeys[K ~string | ~int, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
