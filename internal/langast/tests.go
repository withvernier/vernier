package langast

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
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
		collectTSTests(tree.RootNode(), grammar, src, tsTestScope{}, tests)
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
	ptr, ok := ast.Unparen(fn.Type.Params.List[0].Type).(*ast.StarExpr)
	if !ok {
		return false
	}
	var qualifier string
	switch typ := ast.Unparen(ptr.X).(type) {
	case *ast.Ident:
		if typ.Name == "T" {
			qualifier = "."
		}
	case *ast.SelectorExpr:
		if id, ok := typ.X.(*ast.Ident); ok && typ.Sel.Name == "T" {
			qualifier = id.Name
		}
	}
	if qualifier == "" || qualifier == "_" {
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
		if alias == qualifier {
			return true
		}
	}
	return false
}

type tsTestScope struct {
	localTest, localIt bool
}

func collectTSTests(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, scope tsTestScope, out map[string]struct{}) {
	eachTSLocalFunction(node, lang, func(id *gotreesitter.Node) {
		switch id.Text(src) {
		case "test":
			scope.localTest = true
		case "it":
			scope.localIt = true
		}
	})
	if node.Type(lang) == "call_expression" {
		fn := node.ChildByFieldName("function", lang)
		switch scope.callee(fn, lang, src) {
		case "describe.skip", "xdescribe", "suite.skip", "test.describe.skip", "test.skip", "it.skip", "xtest", "xit",
			"describe.concurrent.skip", "describe.skip.concurrent", "test.concurrent.skip", "it.concurrent.skip":
			return
		case "test", "it", "test.only", "it.only", "test.concurrent", "it.concurrent",
			"test.concurrent.only", "it.concurrent.only", "test.only.concurrent", "it.only.concurrent":
			args := node.ChildByFieldName("arguments", lang)
			if title, ok := tsTestTitle(args, lang, src); ok && title != "" {
				out[title] = struct{}{}
			}
		}
	}
	eachChild(node, func(ch *gotreesitter.Node) {
		collectTSTests(ch, lang, src, scope, out)
	})
}

// Match the identifier and up to two modifiers, ignoring whitespace and comments.
func (scope tsTestScope) callee(fn *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	suffix := ""
	for i := 0; i <= 2 && fn != nil; i++ {
		switch fn.Type(lang) {
		case "identifier":
			name := fn.Text(src)
			if name == "test" && scope.localTest || name == "it" && scope.localIt {
				return ""
			}
			return name + suffix
		case "member_expression":
			suffix = "." + fieldText(fn, "property", lang, src) + suffix
			fn = fn.ChildByFieldName("object", lang)
		default:
			return ""
		}
	}
	return ""
}

func tsTestTitle(args *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (string, bool) {
	var first *gotreesitter.Node
	for i := 0; args != nil && i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg.Type(lang) == "comment" {
			continue
		}
		if first != nil {
			return unquoteJSString(first, lang, src)
		}
		first = arg
	}
	return "", false
}

func unquoteJSString(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (string, bool) {
	switch node.Type(lang) {
	case "template_string":
		if firstChildTextByTypes(node, lang, src, "template_substitution") != "" {
			return "", false
		}
	case "string":
	default:
		return "", false
	}
	raw := node.Text(src)
	if len(raw) < 2 || raw[0] != raw[len(raw)-1] {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	var decoded strings.Builder
	for {
		i := strings.IndexByte(inner, '\\')
		if i < 0 {
			decoded.WriteString(inner)
			return decoded.String(), true
		}
		decoded.WriteString(inner[:i])
		inner = inner[i:]
		if len(inner) == 1 {
			return "", false
		}
		if inner[1] == '\n' || inner[1] == '\r' {
			inner = strings.TrimPrefix(inner[1:], "\r")
			inner = strings.TrimPrefix(inner, "\n")
			continue
		}
		r, tail, ok := jsEscapedRune(inner)
		if !ok {
			return "", false
		}
		decoded.WriteRune(r)
		inner = tail
	}
}

// JS permits both fixed-width UTF-16 escapes (including surrogate pairs)
// and braced Unicode code points in all three string delimiters.
func jsEscapedRune(escape string) (rune, string, bool) {
	s := escape[1:]
	switch s[0] {
	case 'u':
		if strings.HasPrefix(s, "u{") {
			digits, tail, closed := strings.Cut(s[2:], "}")
			n, err := strconv.ParseUint(digits, 16, 32)
			return rune(n), tail, closed && err == nil && utf8.ValidRune(rune(n))
		}
		if len(s) < 5 {
			return 0, "", false
		}
		n, err := strconv.ParseUint(s[1:5], 16, 16)
		if err != nil || !utf16.IsSurrogate(rune(n)) {
			return rune(n), s[5:], err == nil
		}
		if len(s) < 11 || !strings.HasPrefix(s[5:], "\\u") {
			return 0, "", false
		}
		low, err := strconv.ParseUint(s[7:11], 16, 16)
		r := utf16.DecodeRune(rune(n), rune(low))
		return r, s[11:], err == nil && r != utf8.RuneError
	case '0':
		return 0, s[1:], true
	case 'x', 'b', 'f', 'n', 'r', 't', 'v':
		r, _, tail, err := strconv.UnquoteChar(escape, 0)
		return r, tail, err == nil
	default:
		r, size := utf8.DecodeRuneInString(s)
		return r, s[size:], true
	}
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
