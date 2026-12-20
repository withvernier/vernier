package erosion

import (
	"fmt"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

func parseErosionAST(lang string, data []byte) (*gotreesitter.Tree, *gotreesitter.Language, string) {
	grammar, err := langast.Grammar(langast.Language(lang))
	if err != nil {
		return nil, nil, err.Error()
	}
	tree, err := gotreesitter.NewParser(grammar).Parse(data)
	if err != nil {
		return nil, nil, err.Error()
	}
	if tree == nil || tree.RootNode() == nil {
		return nil, nil, "empty AST"
	}
	if root := tree.RootNode(); root.HasError() || root.HasErrorOrMissing() {
		detail := formatASTParseError(root, grammar, lang)
		tree.Release()
		return nil, nil, detail
	}
	return tree, grammar, ""
}

func collectTSFunctions(container *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	for i := range container.NamedChildCount() {
		collectTSStatement(container.NamedChild(i), lang, src, prefix, emit)
	}
}

func collectTSStatement(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "export_statement":
		if decl := node.ChildByFieldName("declaration", lang); decl != nil {
			collectTSStatement(decl, lang, src, prefix, emit)
		} else if val := node.ChildByFieldName("value", lang); val != nil {
			if fn := unwrapTSFunctionNode(val, lang, src); fn != nil {
				name := langast.FieldText(fn, "name", lang, src)
				if name == "" {
					name = "default"
				}
				emit(qualifyErosionSymbol(prefix, name), astNodeLines(fn))
			} else if val.Type(lang) == "class" {
				collectTSStatement(val, lang, src, prefix, emit)
			}
		} else {
			collectTSFunctions(node, lang, src, prefix, emit)
		}
	case "function_declaration", "generator_function_declaration":
		name := langast.FieldText(node, "name", lang, src)
		if name == "" {
			name = "default"
		}
		emit(qualifyErosionSymbol(prefix, name), astNodeLines(node))
	case "lexical_declaration", "variable_declaration":
		for i := range node.NamedChildCount() {
			decl := node.NamedChild(i)
			if decl == nil || decl.Type(lang) != "variable_declarator" {
				continue
			}
			nameNode := decl.ChildByFieldName("name", lang)
			if nameNode != nil && nameNode.Type(lang) == "identifier" {
				if fn := unwrapTSFunctionNode(decl.ChildByFieldName("value", lang), lang, src); fn != nil {
					emit(qualifyErosionSymbol(prefix, nameNode.Text(src)), astNodeLines(fn))
				}
			}
		}
	case "class_declaration", "abstract_class_declaration", "class":
		className := langast.FieldText(node, "name", lang, src)
		if className == "" {
			className = "default"
		}
		collectTSClassMembers(node.ChildByFieldName("body", lang), lang, src, qualifyErosionSymbol(prefix, className), emit)
	case "internal_module", "module":
		if body := node.ChildByFieldName("body", lang); body != nil {
			collectTSFunctions(body, lang, src, qualifyErosionSymbol(prefix, langast.FieldText(node, "name", lang, src)), emit)
		}
	}
}

func collectTSClassMembers(body *gotreesitter.Node, lang *gotreesitter.Language, src []byte, classPrefix string, emit func(string, int)) {
	if body == nil {
		return
	}
	for i := range body.NamedChildCount() {
		m := body.NamedChild(i)
		if m == nil {
			continue
		}
		switch m.Type(lang) {
		case "method_definition":
			emit(qualifyErosionSymbol(classPrefix, langast.FieldText(m, "name", lang, src)), astNodeLines(m))
		case "public_field_definition", "field_definition":
			if fn := unwrapTSFunctionNode(m.ChildByFieldName("value", lang), lang, src); fn != nil {
				emit(qualifyErosionSymbol(classPrefix, langast.FieldText(m, "name", lang, src)), astNodeLines(fn))
			}
		}
	}
}

func unwrapTSFunctionNode(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) *gotreesitter.Node {
	for range 6 {
		if node == nil {
			return nil
		}
		switch node.Type(lang) {
		case "arrow_function", "function_expression", "generator_function", "function_declaration", "generator_function_declaration":
			return node
		case "parenthesized_expression", "as_expression", "satisfies_expression", "non_null_expression":
			node = node.NamedChild(0)
		case "type_assertion":
			if n := node.NamedChildCount(); n > 0 {
				node = node.NamedChild(n - 1)
			} else {
				return nil
			}
		case "call_expression":
			callee := node.ChildByFieldName("function", lang)
			args := node.ChildByFieldName("arguments", lang)
			if callee == nil || args == nil || args.NamedChildCount() == 0 {
				return nil
			}
			switch strings.TrimSpace(callee.Text(src)) {
			case "memo", "forwardRef", "lazy", "React.memo", "React.forwardRef", "React.lazy":
				node = args.NamedChild(0)
			default:
				return nil
			}
		default:
			return nil
		}
	}
	return nil
}

func collectJavaFunctions(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration", "interface_declaration", "record_declaration", "enum_declaration", "annotation_type_declaration":
		nextPrefix := qualifyErosionSymbol(prefix, langast.FieldText(node, "name", lang, src))
		for i := range node.NamedChildCount() {
			collectJavaFunctions(node.NamedChild(i), lang, src, nextPrefix, emit)
		}
		return
	case "method_declaration":
		if node.ChildByFieldName("body", lang) != nil {
			emit(qualifyErosionSymbol(prefix, langast.FieldText(node, "name", lang, src)), astNodeLines(node))
		}
		return
	case "constructor_declaration", "compact_constructor_declaration":
		name := langast.FieldText(node, "name", lang, src)
		if name == "" {
			name = langast.FirstChildTextByTypes(node, lang, src, "identifier")
		}
		emit(qualifyErosionSymbol(prefix, name), astNodeLines(node))
		return
	}
	for i := range node.NamedChildCount() {
		collectJavaFunctions(node.NamedChild(i), lang, src, prefix, emit)
	}
}

func collectSwiftFunctions(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration", "protocol_declaration":
		name := langast.FieldText(node, "name", lang, src)
		if name == "" {
			name = langast.FirstChildTextByTypes(node, lang, src, "type_identifier", "user_type", "simple_identifier")
		}
		nextPrefix := qualifyErosionSymbol(prefix, name)
		for i := range node.NamedChildCount() {
			collectSwiftFunctions(node.NamedChild(i), lang, src, nextPrefix, emit)
		}
		return
	case "function_declaration":
		if hasNamedChildType(node, lang, "function_body") {
			name := langast.FieldText(node, "name", lang, src)
			if name == "" {
				name = langast.FirstChildTextByTypes(node, lang, src, "simple_identifier")
			}
			emit(qualifyErosionSymbol(prefix, name), astNodeLines(node))
		}
		return
	case "init_declaration":
		if hasNamedChildType(node, lang, "function_body") {
			emit(qualifyErosionSymbol(prefix, "init"), astNodeLines(node))
		}
		return
	case "deinit_declaration":
		emit(qualifyErosionSymbol(prefix, "deinit"), astNodeLines(node))
		return
	}
	for i := range node.NamedChildCount() {
		collectSwiftFunctions(node.NamedChild(i), lang, src, prefix, emit)
	}
}

func collectKotlinFunctions(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration", "object_declaration", "companion_object":
		name := langast.FirstChildTextByTypes(node, lang, src, "type_identifier", "simple_identifier", "identifier")
		if name == "" && node.Type(lang) == "companion_object" {
			name = "Companion"
		}
		nextPrefix := qualifyErosionSymbol(prefix, name)
		for i := range node.NamedChildCount() {
			collectKotlinFunctions(node.NamedChild(i), lang, src, nextPrefix, emit)
		}
		return
	case "function_declaration":
		if hasNamedChildType(node, lang, "function_body") {
			name := langast.FirstChildTextByTypes(node, lang, src, "simple_identifier", "identifier")
			emit(qualifyErosionSymbol(prefix, name), astNodeLines(node))
		}
		return
	case "secondary_constructor":
		emit(qualifyErosionSymbol(prefix, "constructor"), astNodeLines(node))
		return
	case "anonymous_initializer":
		emit(qualifyErosionSymbol(prefix, "init"), astNodeLines(node))
		return
	}
	for i := range node.NamedChildCount() {
		collectKotlinFunctions(node.NamedChild(i), lang, src, prefix, emit)
	}
}

func collectPythonFunctions(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_definition":
		nextPrefix := qualifyErosionSymbol(prefix, langast.FieldText(node, "name", lang, src))
		for i := range node.NamedChildCount() {
			collectPythonFunctions(node.NamedChild(i), lang, src, nextPrefix, emit)
		}
		return
	case "function_definition":
		emit(qualifyErosionSymbol(prefix, langast.FieldText(node, "name", lang, src)), astNodeLines(node))
		return
	}
	for i := range node.NamedChildCount() {
		collectPythonFunctions(node.NamedChild(i), lang, src, prefix, emit)
	}
}

func collectRustFunctions(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, emit func(string, int)) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "impl_item":
		typeName := langast.FieldText(node, "type", lang, src)
		if idx := strings.IndexByte(typeName, '<'); idx > 0 {
			typeName = typeName[:idx]
		}
		nextPrefix := qualifyErosionSymbol(prefix, strings.TrimSpace(typeName))
		for i := range node.NamedChildCount() {
			collectRustFunctions(node.NamedChild(i), lang, src, nextPrefix, emit)
		}
		return
	case "trait_item", "mod_item":
		nextPrefix := qualifyErosionSymbol(prefix, langast.FieldText(node, "name", lang, src))
		for i := range node.NamedChildCount() {
			collectRustFunctions(node.NamedChild(i), lang, src, nextPrefix, emit)
		}
		return
	case "function_item":
		emit(qualifyErosionSymbol(prefix, langast.FieldText(node, "name", lang, src)), astNodeLines(node))
		return
	}
	for i := range node.NamedChildCount() {
		collectRustFunctions(node.NamedChild(i), lang, src, prefix, emit)
	}
}

func qualifyErosionSymbol(prefix, name string) string {
	if prefix == "" || name == "" {
		return prefix + name
	}
	return prefix + "." + name
}

func astNodeLines(node *gotreesitter.Node) int {
	return max(int(node.EndPoint().Row)-int(node.StartPoint().Row)+1, 1)
}

func hasNamedChildType(node *gotreesitter.Node, lang *gotreesitter.Language, want string) bool {
	if node == nil {
		return false
	}
	for i := range node.NamedChildCount() {
		if child := node.NamedChild(i); child != nil && child.Type(lang) == want {
			return true
		}
	}
	return false
}

func formatASTParseError(root *gotreesitter.Node, lang *gotreesitter.Language, langID string) string {
	var find func(*gotreesitter.Node) *gotreesitter.Node
	find = func(n *gotreesitter.Node) *gotreesitter.Node {
		if n == nil || n.IsError() || n.IsMissing() {
			return n
		}
		for i := range n.ChildCount() {
			if found := find(n.Child(i)); found != nil {
				return found
			}
		}
		return nil
	}
	if errNode := find(root); errNode != nil {
		return fmt.Sprintf("syntax error near line %d (%s)", int(errNode.StartPoint().Row)+1, errNode.Type(lang))
	}
	return langast.DisplayName(langast.Language(langID)) + " syntax error"
}
