package langast

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// HasSymbol reports whether filePath contains a declared symbol matching name.
// Supported forms include bare identifiers ("Foo", "run") and qualified members ("Type.Method", "Outer.Inner.run", "Type::fn").
func HasSymbol(filePath string, src []byte, name string) (bool, error) {
	target := strings.TrimSpace(name)
	if target == "" {
		return false, nil
	}
	lang := DetectByPath(filePath)
	if lang == LangUnknown {
		return false, fmt.Errorf("неподдерживаемый исходный файл %q", filePath)
	}
	if lang == LangGo {
		return hasGoSymbol(filePath, src, target)
	}
	tree, grammar, err := Parse(lang, src)
	if err != nil {
		return false, fmt.Errorf("%s (%q): %w", DisplayName(lang), filePath, err)
	}
	defer tree.Release()

	symbols := make(map[string]struct{})
	switch lang {
	case LangJava:
		collectJavaSymbols(tree.RootNode(), grammar, src, "", symbols)
	case LangKotlin:
		collectKotlinSymbols(tree.RootNode(), grammar, src, "", symbols)
	case LangTS, LangTSX, LangJS, LangJSX:
		collectTSSymbols(tree.RootNode(), grammar, src, "", symbols)
	case LangSwift:
		collectSwiftSymbols(tree.RootNode(), grammar, src, "", symbols)
	case LangPython:
		collectPythonSymbols(tree.RootNode(), grammar, src, "", symbols)
	case LangRust:
		collectRustSymbols(tree.RootNode(), grammar, src, "", symbols)
	}
	_, ok := symbols[target]
	return ok, nil
}

func hasGoSymbol(filePath string, src []byte, target string) (bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filePath, src, parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body == nil {
				continue
			}
			if d.Name.Name == target {
				return true, nil
			}
			if recv := goReceiverTypeName(d.Recv); recv != "" && recv+"."+d.Name.Name == target {
				return true, nil
			}
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.Name == target {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func goReceiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.IndexListExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

func recordSymbol(symbols map[string]struct{}, prefix, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	symbols[name] = struct{}{}
	if prefix != "" {
		symbols[prefix+"."+name] = struct{}{}
	}
}

func fieldText(node *gotreesitter.Node, field string, lang *gotreesitter.Language, src []byte) string {
	if node == nil {
		return ""
	}
	child := node.ChildByFieldName(field, lang)
	if child == nil {
		return ""
	}
	return strings.TrimSpace(child.Text(src))
}

func firstChildTextByTypes(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, types ...string) string {
	if node == nil {
		return ""
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if child == nil {
			continue
		}
		ct := child.Type(lang)
		for _, want := range types {
			if ct == want {
				return strings.TrimSpace(child.Text(src))
			}
		}
	}
	return ""
}

func collectJavaSymbols(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration", "interface_declaration", "record_declaration", "enum_declaration", "annotation_type_declaration":
		name := fieldText(node, "name", lang, src)
		recordSymbol(out, prefix, name)
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectJavaSymbols(node.NamedChild(i), lang, src, nextPrefix, out)
		}
		return
	case "method_declaration", "constructor_declaration", "compact_constructor_declaration":
		name := fieldText(node, "name", lang, src)
		recordSymbol(out, prefix, name)
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectJavaSymbols(node.NamedChild(i), lang, src, prefix, out)
	}
}

func collectKotlinSymbols(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration", "object_declaration":
		name := firstChildTextByTypes(node, lang, src, "type_identifier", "simple_identifier", "identifier")
		recordSymbol(out, prefix, name)
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectKotlinSymbols(node.NamedChild(i), lang, src, nextPrefix, out)
		}
		return
	case "function_declaration":
		name := firstChildTextByTypes(node, lang, src, "simple_identifier", "identifier")
		recordSymbol(out, prefix, name)
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectKotlinSymbols(node.NamedChild(i), lang, src, prefix, out)
	}
}

func collectTSSymbols(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration", "abstract_class_declaration":
		name := fieldText(node, "name", lang, src)
		recordSymbol(out, prefix, name)
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectTSSymbols(node.NamedChild(i), lang, src, nextPrefix, out)
		}
		return
	case "function_declaration", "generator_function_declaration", "interface_declaration", "type_alias_declaration", "enum_declaration", "method_definition":
		name := fieldText(node, "name", lang, src)
		recordSymbol(out, prefix, name)
		return
	case "variable_declarator":
		if prefix == "" {
			name := fieldText(node, "name", lang, src)
			if name != "" && !strings.HasPrefix(name, "{") && !strings.HasPrefix(name, "[") {
				recordSymbol(out, "", name)
			}
		}
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectTSSymbols(node.NamedChild(i), lang, src, prefix, out)
	}
}

func collectSwiftSymbols(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration", "protocol_declaration":
		name := fieldText(node, "name", lang, src)
		if name == "" {
			name = firstChildTextByTypes(node, lang, src, "type_identifier", "user_type", "simple_identifier")
		}
		recordSymbol(out, prefix, name)
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectSwiftSymbols(node.NamedChild(i), lang, src, nextPrefix, out)
		}
		return
	case "function_declaration", "protocol_function_declaration":
		name := fieldText(node, "name", lang, src)
		if name == "" {
			name = firstChildTextByTypes(node, lang, src, "simple_identifier")
		}
		recordSymbol(out, prefix, name)
		return
	case "init_declaration":
		recordSymbol(out, prefix, "init")
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectSwiftSymbols(node.NamedChild(i), lang, src, prefix, out)
	}
}

func collectPythonSymbols(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_definition":
		name := fieldText(node, "name", lang, src)
		recordSymbol(out, prefix, name)
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectPythonSymbols(node.NamedChild(i), lang, src, nextPrefix, out)
		}
		return
	case "function_definition":
		name := fieldText(node, "name", lang, src)
		recordSymbol(out, prefix, name)
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectPythonSymbols(node.NamedChild(i), lang, src, prefix, out)
	}
}

func collectRustSymbols(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "struct_item", "enum_item", "trait_item":
		name := fieldText(node, "name", lang, src)
		recordSymbol(out, prefix, name)
		return
	case "impl_item":
		typeName := fieldText(node, "type", lang, src)
		if idx := strings.IndexByte(typeName, '<'); idx > 0 {
			typeName = typeName[:idx]
		}
		nextPrefix := qualifyPrefix(prefix, strings.TrimSpace(typeName))
		for i := 0; i < node.NamedChildCount(); i++ {
			collectRustSymbols(node.NamedChild(i), lang, src, nextPrefix, out)
		}
		return
	case "function_item":
		name := fieldText(node, "name", lang, src)
		recordSymbol(out, prefix, name)
		if prefix != "" && name != "" {
			out[prefix+"::"+name] = struct{}{}
		}
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectRustSymbols(node.NamedChild(i), lang, src, prefix, out)
	}
}

func qualifyPrefix(prefix, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return prefix
	}
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}
