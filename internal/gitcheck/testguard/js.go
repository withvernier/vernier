package testguard

import (
	"slices"
	"strconv"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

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

type jsTestAnalyzer struct {
	lang       *gotreesitter.Language
	src        []byte
	result     map[string]testFuncSummary
	nameCounts map[string]int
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

	analyzer := &jsTestAnalyzer{
		lang:       lang,
		src:        src,
		result:     result,
		nameCounts: map[string]int{},
	}
	analyzer.walk(tree.RootNode(), nil, 0)
	return result, nil
}

func (a *jsTestAnalyzer) walk(node *gotreesitter.Node, suites []string, inheritedSkipLine int) {
	if node == nil {
		return
	}
	nt := node.Type(a.lang)
	if isIgnoredJSLiteralOrComment(nt) {
		return
	}
	if nt == "call_expression" && a.handleCall(node, suites, inheritedSkipLine) {
		return
	}
	for i := range node.NamedChildCount() {
		a.walk(node.NamedChild(i), suites, inheritedSkipLine)
	}
}

func (a *jsTestAnalyzer) handleCall(node *gotreesitter.Node, suites []string, inheritedSkipLine int) bool {
	fnNode := node.ChildByFieldName("function", a.lang)
	argsNode := node.ChildByFieldName("arguments", a.lang)
	parts, _ := extractJSCallChain(fnNode, a.lang, a.src)
	if len(parts) == 0 {
		return false
	}
	if isJSDescribeCall(parts) {
		return a.handleDescribeCall(node, argsNode, parts, suites, inheritedSkipLine)
	}
	if isJSTestCall(parts) {
		return a.handleTestCall(node, argsNode, parts, suites, inheritedSkipLine)
	}
	return false
}

func (a *jsTestAnalyzer) handleDescribeCall(
	node, argsNode *gotreesitter.Node,
	parts, suites []string,
	inheritedSkipLine int,
) bool {
	suiteName, bodyNode := extractJSSuiteArgs(argsNode, a.lang, a.src)
	if bodyNode == nil {
		return false
	}
	nextSuites := suites
	if suiteName != "" {
		nextSuites = append(append([]string(nil), suites...), suiteName)
	}
	skipLine := inheritedSkipLine
	if isJSSkippedSuite(parts) && skipLine == 0 {
		skipLine = nodeLine(node)
	}
	a.walk(bodyNode, nextSuites, skipLine)
	return true
}

func (a *jsTestAnalyzer) handleTestCall(
	node, argsNode *gotreesitter.Node,
	parts, suites []string,
	inheritedSkipLine int,
) bool {
	testName, bodyNode, hasName := extractJSTestArgs(argsNode, a.lang, a.src)
	isTodo := slices.Contains(parts[1:], "todo")
	skipped := isJSSkippedTest(parts)
	if !hasName || (bodyNode == nil && !isTodo && !skipped) {
		return false
	}
	fullName := testName
	if len(suites) > 0 {
		fullName = strings.Join(suites, " > ") + " > " + testName
	}
	var skipLines []int
	if inheritedSkipLine > 0 {
		skipLines = append(skipLines, inheritedSkipLine)
	}
	if skipped {
		skipLines = append(skipLines, nodeLine(node))
	}
	assertions := 0
	bodyHash := ""
	if bodyNode != nil {
		bodyAssertions, bodySkips := inspectJSTestBody(bodyNode, a.lang, a.src)
		assertions = bodyAssertions
		skipLines = append(skipLines, bodySkips...)
		bodyHash = hashTreeSitterBody(bodyNode, a.lang, a.src)
	}
	registerTestSummary(a.result, a.nameCounts, fullName, nodeLine(node), assertions, skipLines, bodyHash)
	return true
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
