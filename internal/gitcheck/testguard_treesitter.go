package gitcheck

import (
	"crypto/sha256"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

type testLang int

const (
	langNone testLang = iota
	langGo
	langTS
	langTSX
	langJS
	langPython
	langJava
	langSwift
)

// classifyTestFile determines the supported AST analyzer for a repository-relative test file path.
func classifyTestFile(filePath string) testLang {
	norm := filepath.ToSlash(strings.TrimSpace(filePath))
	if norm == "" {
		return langNone
	}
	base := strings.ToLower(path.Base(norm))
	switch {
	case strings.HasSuffix(base, "_test.go"):
		return langGo
	case strings.HasSuffix(base, ".test.ts"), strings.HasSuffix(base, ".spec.ts"):
		return langTS
	case strings.HasSuffix(base, ".test.tsx"), strings.HasSuffix(base, ".spec.tsx"):
		return langTSX
	case strings.HasSuffix(base, ".test.js"), strings.HasSuffix(base, ".spec.js"),
		strings.HasSuffix(base, ".test.jsx"), strings.HasSuffix(base, ".spec.jsx"),
		strings.HasSuffix(base, ".test.mjs"), strings.HasSuffix(base, ".spec.mjs"),
		strings.HasSuffix(base, ".test.cjs"), strings.HasSuffix(base, ".spec.cjs"):
		return langJS
	case strings.HasSuffix(base, ".py") && (strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")):
		return langPython
	case langast.DetectByPath(norm) == langast.LangJava && langast.IsTestPath(norm):
		return langJava
	case langast.DetectByPath(norm) == langast.LangSwift && langast.IsTestPath(norm):
		return langSwift
	default:
		return langNone
	}
}

func treeSitterLanguage(kind testLang) (*gotreesitter.Language, error) {
	switch kind {
	case langTS:
		return langast.Grammar(langast.LangTS)
	case langTSX:
		return langast.Grammar(langast.LangTSX)
	case langJS:
		return langast.Grammar(langast.LangJS)
	case langPython:
		return langast.Grammar(langast.LangPython)
	case langJava:
		return langast.Grammar(langast.LangJava)
	case langSwift:
		return langast.Grammar(langast.LangSwift)
	default:
		return nil, fmt.Errorf("неподдерживаемый язык AST-анализа: %d", kind)
	}
}

func parseTreeSitter(kind testLang, filename string, src []byte) (*gotreesitter.Tree, *gotreesitter.Language, error) {
	lang, err := treeSitterLanguage(kind)
	if err != nil {
		return nil, nil, err
	}
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(src)
	if err != nil {
		return nil, nil, fmt.Errorf("не удалось разобрать тестовый файл %q: %w", filename, err)
	}
	if tree == nil || tree.RootNode() == nil {
		return nil, nil, fmt.Errorf("пустое AST-дерево для тестового файла %q", filename)
	}
	root := tree.RootNode()
	if root.HasError() || root.HasErrorOrMissing() {
		tree.Release()
		return nil, nil, fmt.Errorf("синтаксическая ошибка в тестовом файле %q", filename)
	}
	return tree, lang, nil
}

func nodeLine(n *gotreesitter.Node) int {
	if n == nil {
		return 0
	}
	return int(n.StartPoint().Row) + 1
}

func registerTestSummary(result map[string]testFuncSummary, nameCounts map[string]int, baseName string, line int, assertions int, skipLines []int, bodyHash string) {
	nameCounts[baseName]++
	key := baseName
	if nameCounts[baseName] > 1 {
		key = fmt.Sprintf("%s #%d", baseName, nameCounts[baseName])
	}
	slices.Sort(skipLines)
	result[key] = testFuncSummary{
		name:       key,
		line:       line,
		assertions: assertions,
		skipLines:  skipLines,
		bodyHash:   bodyHash,
	}
}

func hashTreeSitterBody(body *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if body == nil || lang == nil {
		return ""
	}
	h := sha256.New()
	count := 0

	var walk func(node *gotreesitter.Node)
	walk = func(node *gotreesitter.Node) {
		if node == nil {
			return
		}
		nt := node.Type(lang)
		if nt == "comment" || nt == "line_comment" || nt == "block_comment" || nt == "multiline_comment" || nt == "hash_bang_line" {
			return
		}
		if node.ChildCount() == 0 {
			raw := node.Text(src)
			var norm string
			switch nt {
			case "string_fragment", "string_content", "template_chars":
				norm = raw
			case "jsx_text":
				norm = strings.Join(strings.Fields(raw), " ")
				if norm == "" {
					return
				}
			default:
				norm = strings.TrimSpace(raw)
				if norm == "" || norm == ";" {
					return
				}
			}
			count++
			_, _ = h.Write([]byte(nt))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(norm))
			_, _ = h.Write([]byte{0x1f})
			return
		}
		for i := range node.ChildCount() {
			walk(node.Child(i))
		}
	}

	walk(body)
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func isIgnoredJSLiteralOrComment(nodeType string) bool {
	switch nodeType {
	case "comment", "hash_bang_line",
		"string", "string_fragment", "template_string", "template_chars",
		"regex", "regex_pattern", "number":
		return true
	default:
		return false
	}
}

func analyzeJSTestSource(kind testLang, filename string, src []byte) (map[string]testFuncSummary, error) {
	result := map[string]testFuncSummary{}
	if len(strings.TrimSpace(string(src))) == 0 {
		return result, nil
	}
	tree, lang, err := parseTreeSitter(kind, filename, src)
	if err != nil {
		return nil, err
	}
	defer tree.Release()

	nameCounts := map[string]int{}

	var walkTop func(node *gotreesitter.Node, suites []string, inheritedSkipLine int)
	walkTop = func(node *gotreesitter.Node, suites []string, inheritedSkipLine int) {
		if node == nil {
			return
		}
		nt := node.Type(lang)
		if isIgnoredJSLiteralOrComment(nt) {
			return
		}
		if nt == "call_expression" {
			fnNode := node.ChildByFieldName("function", lang)
			argsNode := node.ChildByFieldName("arguments", lang)
			parts, _ := extractJSCallChain(fnNode, lang, src)
			if len(parts) > 0 {
				if isJSDescribeCall(parts) {
					suiteName, bodyNode := extractJSSuiteArgs(argsNode, lang, src)
					if bodyNode != nil {
						nextSuites := suites
						if suiteName != "" {
							nextSuites = append(append([]string(nil), suites...), suiteName)
						}
						skipLine := inheritedSkipLine
						if isJSSkippedSuite(parts) && skipLine == 0 {
							skipLine = nodeLine(node)
						}
						walkTop(bodyNode, nextSuites, skipLine)
						return
					}
				}
				if isJSTestCall(parts) {
					testName, bodyNode, hasName := extractJSTestArgs(argsNode, lang, src)
					isTodo := slices.Contains(parts[1:], "todo")
					if hasName && (bodyNode != nil || isTodo || isJSSkippedTest(parts)) {
						fullName := testName
						if len(suites) > 0 {
							fullName = strings.Join(suites, " > ") + " > " + testName
						}
						var skipLines []int
						if inheritedSkipLine > 0 {
							skipLines = append(skipLines, inheritedSkipLine)
						}
						if isJSSkippedTest(parts) {
							skipLines = append(skipLines, nodeLine(node))
						}
						assertions := 0
						bodyHash := ""
						if bodyNode != nil {
							bodyAssertions, bodySkips := inspectJSTestBody(bodyNode, lang, src)
							assertions = bodyAssertions
							skipLines = append(skipLines, bodySkips...)
							bodyHash = hashTreeSitterBody(bodyNode, lang, src)
						}
						registerTestSummary(result, nameCounts, fullName, nodeLine(node), assertions, skipLines, bodyHash)
						return
					}
				}
			}
		}

		for i := range node.NamedChildCount() {
			walkTop(node.NamedChild(i), suites, inheritedSkipLine)
		}
	}

	walkTop(tree.RootNode(), nil, 0)
	return result, nil
}

func extractJSCallChain(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) ([]string, bool) {
	if node == nil {
		return nil, false
	}
	switch node.Type(lang) {
	case "identifier", "this":
		return []string{node.Text(src)}, false
	case "member_expression":
		obj := node.ChildByFieldName("object", lang)
		prop := node.ChildByFieldName("property", lang)
		if prop == nil {
			return nil, false
		}
		base, isEach := extractJSCallChain(obj, lang, src)
		if len(base) == 0 {
			return nil, false
		}
		return append(base, prop.Text(src)), isEach
	case "call_expression":
		// Handle curried `test.each(cases)("name", fn)` and `describe.each(cases)("name", fn)`.
		innerFn := node.ChildByFieldName("function", lang)
		parts, _ := extractJSCallChain(innerFn, lang, src)
		if len(parts) >= 2 && parts[len(parts)-1] == "each" {
			return parts[:len(parts)-1], true
		}
		return nil, false
	case "parenthesized_expression":
		if node.NamedChildCount() == 1 {
			return extractJSCallChain(node.NamedChild(0), lang, src)
		}
		return nil, false
	default:
		return nil, false
	}
}

func isJSDescribeCall(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	switch parts[0] {
	case "describe", "xdescribe", "fdescribe":
		return true
	default:
		return false
	}
}

func isJSSkippedSuite(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	return parts[0] == "xdescribe" || slices.Contains(parts[1:], "skip")
}

func isJSTestCall(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	switch parts[0] {
	case "test", "it", "xit", "xtest", "fit", "ftest":
		return true
	default:
		return false
	}
}

func isJSSkippedTest(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	return parts[0] == "xit" || parts[0] == "xtest" ||
		slices.Contains(parts[1:], "skip") || slices.Contains(parts[1:], "todo")
}

func extractJSSuiteArgs(argsNode *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (string, *gotreesitter.Node) {
	if argsNode == nil || argsNode.NamedChildCount() < 2 {
		return "", nil
	}
	name, ok := extractJSStringArg(argsNode.NamedChild(0), lang, src)
	if !ok {
		return "", nil
	}
	for i := 1; i < argsNode.NamedChildCount(); i++ {
		arg := argsNode.NamedChild(i)
		if isJSFunctionNode(arg.Type(lang)) {
			return name, arg
		}
	}
	return name, nil
}

func extractJSTestArgs(argsNode *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (string, *gotreesitter.Node, bool) {
	if argsNode == nil || argsNode.NamedChildCount() < 1 {
		return "", nil, false
	}
	name, ok := extractJSStringArg(argsNode.NamedChild(0), lang, src)
	if !ok {
		return "", nil, false
	}
	for i := 1; i < argsNode.NamedChildCount(); i++ {
		arg := argsNode.NamedChild(i)
		if isJSFunctionNode(arg.Type(lang)) {
			return name, arg, true
		}
	}
	return name, nil, true
}

func isJSFunctionNode(nodeType string) bool {
	switch nodeType {
	case "arrow_function", "function_expression", "function", "generator_function":
		return true
	default:
		return false
	}
}

func extractJSStringArg(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (string, bool) {
	if node == nil {
		return "", false
	}
	switch node.Type(lang) {
	case "string":
		raw := strings.TrimSpace(node.Text(src))
		if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] == raw[0] {
			if raw[0] == '"' {
				if unq, err := strconv.Unquote(raw); err == nil {
					return unq, true
				}
			}
			return raw[1 : len(raw)-1], true
		}
		return raw, raw != ""
	case "template_string":
		raw := strings.TrimSpace(node.Text(src))
		if len(raw) >= 2 && raw[0] == '`' && raw[len(raw)-1] == '`' {
			return raw[1 : len(raw)-1], true
		}
		return raw, raw != ""
	default:
		return "", false
	}
}

func inspectJSTestBody(body *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (int, []int) {
	assertions := 0
	var skipLines []int

	var walk func(node *gotreesitter.Node)
	walk = func(node *gotreesitter.Node) {
		if node == nil {
			return
		}
		nt := node.Type(lang)
		if isIgnoredJSLiteralOrComment(nt) {
			return
		}
		if nt == "call_expression" {
			fnNode := node.ChildByFieldName("function", lang)
			parts, _ := extractJSCallChain(fnNode, lang, src)
			if len(parts) > 0 {
				if isJSAssertionCall(parts) {
					assertions++
				} else if isJSInBodySkipCall(parts) {
					skipLines = append(skipLines, nodeLine(node))
				}
			}
		}
		for i := range node.NamedChildCount() {
			walk(node.NamedChild(i))
		}
	}

	walk(body)
	slices.Sort(skipLines)
	return assertions, skipLines
}

func isJSAssertionCall(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	switch parts[0] {
	case "expect":
		if len(parts) == 1 {
			return true
		}
		// Handle Playwright/Vitest expect.soft(...) / expect.poll(...).
		return len(parts) == 2 && (parts[1] == "soft" || parts[1] == "poll")
	case "assert":
		// Matches assert(...) and assert.equal(...), assert.strictEqual(...), etc.
		return true
	default:
		return false
	}
}

func isJSInBodySkipCall(parts []string) bool {
	if len(parts) != 2 {
		return false
	}
	if parts[1] != "skip" && parts[1] != "todo" {
		return false
	}
	switch parts[0] {
	case "t", "ctx", "context", "this", "test", "it":
		return true
	default:
		return false
	}
}

func fieldText(node *gotreesitter.Node, field string, lang *gotreesitter.Language, src []byte) string {
	if node != nil {
		if child := node.ChildByFieldName(field, lang); child != nil {
			return strings.TrimSpace(child.Text(src))
		}
	}
	return ""
}

func firstNamedChildText(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, types ...string) string {
	if node == nil {
		return ""
	}
	for i := range node.NamedChildCount() {
		if child := node.NamedChild(i); child != nil && slices.Contains(types, child.Type(lang)) {
			return strings.TrimSpace(child.Text(src))
		}
	}
	return ""
}

func findNamedChild(node *gotreesitter.Node, lang *gotreesitter.Language, want string) *gotreesitter.Node {
	if node == nil {
		return nil
	}
	for i := range node.NamedChildCount() {
		if child := node.NamedChild(i); child != nil && child.Type(lang) == want {
			return child
		}
	}
	return nil
}

func qualifyTestSymbol(prefix, name string) string {
	name = strings.TrimSpace(name)
	if prefix == "" {
		return name
	}
	if name == "" {
		return prefix
	}
	return prefix + "." + name
}
