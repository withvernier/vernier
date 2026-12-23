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
	expr := ast.Unparen(recv.List[0].Type)
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = ast.Unparen(star.X)
	}
	switch t := expr.(type) {
	case *ast.IndexExpr:
		expr = t.X
	case *ast.IndexListExpr:
		expr = t.X
	}
	if id, ok := ast.Unparen(expr).(*ast.Ident); ok {
		return id.Name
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
	return FieldText(node, field, lang, src)
}

func firstChildTextByTypes(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, types ...string) string {
	return FirstChildTextByTypes(node, lang, src, types...)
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
			eachTSBinding(node.ChildByFieldName("name", lang), lang, func(id *gotreesitter.Node) {
				recordSymbol(out, "", id.Text(src))
			})
		}
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectTSSymbols(node.NamedChild(i), lang, src, prefix, out)
	}
}

// eachTSBinding visits local names in a binding pattern, excluding property keys,
// type annotations and default value expressions.
func eachTSBinding(pattern *gotreesitter.Node, lang *gotreesitter.Language, visit func(*gotreesitter.Node)) {
	if pattern == nil {
		return
	}
	switch pattern.Type(lang) {
	case "identifier", "shorthand_property_identifier_pattern":
		visit(pattern)
	case "object_pattern", "array_pattern", "rest_pattern", "formal_parameters":
		eachChild(pattern, func(child *gotreesitter.Node) {
			eachTSBinding(child, lang, visit)
		})
	case "pair_pattern":
		eachTSBinding(pattern.ChildByFieldName("value", lang), lang, visit)
	case "assignment_pattern", "object_assignment_pattern":
		eachTSBinding(pattern.ChildByFieldName("left", lang), lang, visit)
	case "required_parameter", "optional_parameter":
		eachTSBinding(pattern.ChildByFieldName("pattern", lang), lang, visit)
	}
}

// tsFunctionValue returns the function assigned to a declarator, including
// parenthesized expressions. The function node determines the header boundary.
func tsFunctionValue(decl *gotreesitter.Node, lang *gotreesitter.Language) *gotreesitter.Node {
	value := decl.ChildByFieldName("value", lang)
	for value != nil && value.Type(lang) == "parenthesized_expression" {
		var inner *gotreesitter.Node
		for i := range value.NamedChildCount() {
			if child := value.NamedChild(i); child != nil && child.Type(lang) != "comment" {
				inner = child
				break
			}
		}
		value = inner
	}
	if value != nil {
		switch value.Type(lang) {
		case "arrow_function", "function_expression", "function", "generator_function":
			return value
		}
	}
	return nil
}

// Visit bindings that can shadow a global test function. Scan declarations
// before calls in the same scope so a hoisted function is seen in either order.
func eachTSLocalFunction(node *gotreesitter.Node, lang *gotreesitter.Language, visit func(*gotreesitter.Node)) {
	switch node.Type(lang) {
	case "program", "statement_block":
		eachChild(node, func(decl *gotreesitter.Node) {
			if decl.Type(lang) == "export_statement" {
				decl = decl.ChildByFieldName("declaration", lang)
				if decl == nil {
					return
				}
			}
			switch decl.Type(lang) {
			case "function_declaration", "generator_function_declaration":
				eachTSBinding(decl.ChildByFieldName("name", lang), lang, visit)
			case "lexical_declaration", "variable_declaration":
				eachChild(decl, func(v *gotreesitter.Node) {
					if tsFunctionValue(v, lang) != nil {
						eachTSBinding(v.ChildByFieldName("name", lang), lang, visit)
					}
				})
			}
		})
	case "function_declaration", "generator_function_declaration", "function_expression", "generator_function", "arrow_function", "method_definition":
		eachTSBinding(node.ChildByFieldName("parameters", lang), lang, visit)
		eachTSBinding(node.ChildByFieldName("parameter", lang), lang, visit)
		if node.Type(lang) == "function_expression" || node.Type(lang) == "generator_function" {
			eachTSBinding(node.ChildByFieldName("name", lang), lang, visit)
		}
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
