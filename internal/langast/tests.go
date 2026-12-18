package langast

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// HasTest reports whether filePath defines an active (non-skipped/non-disabled) test matching testName.
func HasTest(filePath string, src []byte, testName string) (bool, error) {
	target := strings.TrimSpace(testName)
	if target == "" || !IsTestPath(filePath) {
		return false, nil
	}
	lang := DetectByPath(filePath)
	if lang == LangGo {
		return hasGoTest(filePath, src, target)
	}
	tree, grammar, err := Parse(lang, src)
	if err != nil {
		return false, fmt.Errorf("%s (%q): %w", DisplayName(lang), filePath, err)
	}
	defer tree.Release()

	tests := make(map[string]struct{})
	switch lang {
	case LangTS, LangTSX, LangJS, LangJSX:
		collectTSTests(tree.RootNode(), grammar, src, tests)
	case LangJava:
		collectJavaTests(tree.RootNode(), grammar, src, "", false, tests)
	case LangKotlin:
		collectKotlinTests(tree.RootNode(), grammar, src, "", false, tests)
	case LangSwift:
		collectSwiftTests(tree.RootNode(), grammar, src, "", false, tests)
	case LangPython:
		collectPythonTests(tree.RootNode(), grammar, src, "", false, tests)
	case LangRust:
		collectRustTests(tree.RootNode(), grammar, src, tests)
	}
	_, ok := tests[target]
	return ok, nil
}

func hasGoTest(filePath string, src []byte, target string) (bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filePath, src, parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name.Name == target && fn.Body != nil && isGoTestSignature(f, fn) {
			return true, nil
		}
	}
	return false, nil
}

func isGoTestSignature(file *ast.File, fn *ast.FuncDecl) bool {
	suffix, ok := strings.CutPrefix(fn.Name.Name, "Test")
	first, _ := utf8.DecodeRuneInString(suffix)
	if !ok || unicode.IsLower(first) || fn.Recv != nil || fn.Type.TypeParams != nil || fn.Type.Results.NumFields() != 0 || fn.Type.Params.NumFields() != 1 {
		return false
	}
	ptr, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	for _, imp := range file.Imports {
		impPath, _ := strconv.Unquote(imp.Path.Value)
		if impPath != "testing" {
			continue
		}
		alias := "testing"
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if alias == "." {
			id, ok := ptr.X.(*ast.Ident)
			return ok && id.Name == "T"
		}
		if sel, ok := ptr.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "T" {
			id, ok := sel.X.(*ast.Ident)
			return ok && alias != "_" && id.Name == alias
		}
	}
	return false
}

func collectTSTests(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out map[string]struct{}) {
	if node == nil {
		return
	}
	if node.Type(lang) == "call_expression" {
		fnNode := node.ChildByFieldName("function", lang)
		argsNode := node.ChildByFieldName("arguments", lang)
		if fnNode != nil && argsNode != nil && isActiveTSTestCallee(strings.TrimSpace(fnNode.Text(src))) {
			if argsNode.NamedChildCount() >= 2 {
				if title, ok := unquoteJSString(argsNode.NamedChild(0), lang, src); ok && title != "" {
					out[title] = struct{}{}
				}
			}
		}
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectTSTests(node.NamedChild(i), lang, src, out)
	}
}

func isActiveTSTestCallee(callee string) bool {
	switch callee {
	case "test", "it", "test.only", "it.only":
		return true
	default:
		return false
	}
}

func unquoteJSString(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (string, bool) {
	if node == nil {
		return "", false
	}
	switch node.Type(lang) {
	case "string", "template_string":
		raw := strings.TrimSpace(node.Text(src))
		if len(raw) < 2 {
			return "", false
		}
		q := raw[0]
		if raw[len(raw)-1] != q {
			return "", false
		}
		if q == '"' {
			if u, err := strconv.Unquote(raw); err == nil {
				return u, true
			}
		}
		if q == '\'' || q == '`' {
			if q == '`' && strings.Contains(raw, "${") {
				return "", false
			}
			inner := raw[1 : len(raw)-1]
			inner = strings.ReplaceAll(inner, `\'`, `'`)
			inner = strings.ReplaceAll(inner, `\\`, `\`)
			return inner, true
		}
	}
	return "", false
}

func collectJavaTests(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, disabled bool, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration":
		anns := javaAnnotationNames(node, lang, src)
		classDisabled := disabled || hasAnyAnnotation(anns, "Disabled", "Ignore")
		name := fieldText(node, "name", lang, src)
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectJavaTests(node.NamedChild(i), lang, src, nextPrefix, classDisabled, out)
		}
		return
	case "method_declaration":
		anns := javaAnnotationNames(node, lang, src)
		if disabled || hasAnyAnnotation(anns, "Disabled", "Ignore") {
			return
		}
		if hasAnyAnnotation(anns, "Test", "ParameterizedTest", "RepeatedTest", "TestFactory", "TestTemplate", "ArchTest") {
			recordJavaTestName(out, prefix, fieldText(node, "name", lang, src))
		}
		return
	case "field_declaration":
		anns := javaAnnotationNames(node, lang, src)
		if disabled || hasAnyAnnotation(anns, "Disabled", "Ignore") || !hasAnyAnnotation(anns, "ArchTest") {
			return
		}
		for i := 0; i < node.NamedChildCount(); i++ {
			child := node.NamedChild(i)
			if child != nil && child.Type(lang) == "variable_declarator" {
				recordJavaTestName(out, prefix, fieldText(child, "name", lang, src))
			}
		}
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectJavaTests(node.NamedChild(i), lang, src, prefix, disabled, out)
	}
}

func recordJavaTestName(out map[string]struct{}, prefix, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	out[name] = struct{}{}
	if prefix == "" {
		return
	}
	out[prefix+"."+name] = struct{}{}
	if idx := strings.LastIndexByte(prefix, '.'); idx >= 0 {
		out[prefix[idx+1:]+"."+name] = struct{}{}
	}
}

func javaAnnotationNames(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	var out []string
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if child == nil || child.Type(lang) != "modifiers" {
			continue
		}
		for j := 0; j < child.NamedChildCount(); j++ {
			ann := child.NamedChild(j)
			if ann == nil {
				continue
			}
			t := ann.Type(lang)
			if t != "marker_annotation" && t != "annotation" {
				continue
			}
			raw := fieldText(ann, "name", lang, src)
			if raw == "" {
				raw = strings.TrimPrefix(strings.TrimSpace(ann.Text(src)), "@")
				if idx := strings.IndexByte(raw, '('); idx > 0 {
					raw = raw[:idx]
				}
			}
			if idx := strings.LastIndexByte(raw, '.'); idx >= 0 {
				raw = raw[idx+1:]
			}
			out = append(out, strings.TrimSpace(raw))
		}
	}
	return out
}

func hasAnyAnnotation(anns []string, want ...string) bool {
	for _, a := range anns {
		for _, w := range want {
			if a == w {
				return true
			}
		}
	}
	return false
}

func collectKotlinTests(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, disabled bool, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration":
		raw := kotlinModifierText(node, lang, src)
		classDisabled := disabled || strings.Contains(raw, "@Disabled") || strings.Contains(raw, "@Ignore")
		name := firstChildTextByTypes(node, lang, src, "type_identifier", "simple_identifier", "identifier")
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectKotlinTests(node.NamedChild(i), lang, src, nextPrefix, classDisabled, out)
		}
		return
	case "function_declaration":
		raw := kotlinModifierText(node, lang, src)
		if disabled || strings.Contains(raw, "@Disabled") || strings.Contains(raw, "@Ignore") {
			return
		}
		if strings.Contains(raw, "@Test") || strings.Contains(raw, "@ParameterizedTest") || strings.Contains(raw, "@ArchTest") {
			name := firstChildTextByTypes(node, lang, src, "simple_identifier", "identifier")
			recordJavaTestName(out, prefix, name)
		}
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectKotlinTests(node.NamedChild(i), lang, src, prefix, disabled, out)
	}
}

func kotlinModifierText(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if child != nil && child.Type(lang) == "modifiers" {
			return child.Text(src)
		}
	}
	return ""
}

func collectSwiftTests(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, disabled bool, out map[string]struct{}) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration":
		hdr := swiftModifierText(node, lang, src)
		classDisabled := disabled || strings.Contains(hdr, ".disabled")
		name := fieldText(node, "name", lang, src)
		if name == "" {
			name = firstChildTextByTypes(node, lang, src, "type_identifier", "user_type", "simple_identifier")
		}
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectSwiftTests(node.NamedChild(i), lang, src, nextPrefix, classDisabled, out)
		}
		return
	case "function_declaration":
		hdr := swiftModifierText(node, lang, src)
		if disabled || strings.Contains(hdr, ".disabled") {
			return
		}
		name := fieldText(node, "name", lang, src)
		if name == "" {
			name = firstChildTextByTypes(node, lang, src, "simple_identifier")
		}
		if strings.HasPrefix(name, "test") || strings.Contains(hdr, "@Test") {
			recordJavaTestName(out, prefix, name)
		}
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectSwiftTests(node.NamedChild(i), lang, src, prefix, disabled, out)
	}
}

func swiftModifierText(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	var b strings.Builder
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if child == nil {
			continue
		}
		t := child.Type(lang)
		if t == "modifiers" || t == "attribute" {
			b.WriteString(child.Text(src))
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func collectPythonTests(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, disabled bool, out map[string]struct{}) {
	if node == nil {
		return
	}
	if node.Type(lang) == "decorated_definition" {
		decDisabled := disabled
		for i := 0; i < node.NamedChildCount(); i++ {
			child := node.NamedChild(i)
			if child == nil {
				continue
			}
			if child.Type(lang) == "decorator" {
				txt := child.Text(src)
				if strings.Contains(txt, "mark.skip") || strings.Contains(txt, "unittest.skip") || strings.Contains(txt, "@skip") {
					decDisabled = true
				}
				continue
			}
			collectPythonTests(child, lang, src, prefix, decDisabled, out)
		}
		return
	}
	switch node.Type(lang) {
	case "class_definition":
		name := fieldText(node, "name", lang, src)
		nextPrefix := qualifyPrefix(prefix, name)
		for i := 0; i < node.NamedChildCount(); i++ {
			collectPythonTests(node.NamedChild(i), lang, src, nextPrefix, disabled, out)
		}
		return
	case "function_definition":
		if disabled {
			return
		}
		name := fieldText(node, "name", lang, src)
		if strings.HasPrefix(name, "test_") {
			recordJavaTestName(out, prefix, name)
		}
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		collectPythonTests(node.NamedChild(i), lang, src, prefix, disabled, out)
	}
}

func collectRustTests(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out map[string]struct{}) {
	if node == nil {
		return
	}
	var pendingAttrs []string
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if child == nil {
			continue
		}
		switch child.Type(lang) {
		case "attribute_item":
			pendingAttrs = append(pendingAttrs, child.Text(src))
		case "function_item":
			isTest := false
			isIgnored := false
			for _, attr := range pendingAttrs {
				if strings.Contains(attr, "test") {
					isTest = true
				}
				if strings.Contains(attr, "ignore") {
					isIgnored = true
				}
			}
			if isTest && !isIgnored {
				if name := fieldText(child, "name", lang, src); name != "" {
					out[name] = struct{}{}
				}
			}
			pendingAttrs = nil
		default:
			pendingAttrs = nil
			collectRustTests(child, lang, src, out)
		}
	}
}
