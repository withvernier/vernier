package testguard

import (
	"slices"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func analyzeSwiftTestSource(filename string, src []byte) (map[string]testFuncSummary, error) {
	result := map[string]testFuncSummary{}
	if len(strings.TrimSpace(string(src))) == 0 {
		return result, nil
	}
	tree, lang, err := parseTreeSitter(langSwift, filename, src)
	if err != nil {
		return nil, err
	}
	defer tree.Release()

	// Pass 1: collect local non-test helpers containing assertions or skips.
	helpers := map[string]helperSummary{}
	collectSwiftHelpers(tree.RootNode(), lang, src, "", helpers)

	// Pass 2: analyze test functions with 1-level local helper resolution.
	walkSwiftTestNode(tree.RootNode(), lang, src, "", nil, helpers, result, map[string]int{})
	return result, nil
}

func collectSwiftHelpers(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, helpers map[string]helperSummary) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration":
		nextPrefix := qualifyTestSymbol(prefix, swiftTypeDeclName(node, lang, src))
		for i := range node.NamedChildCount() {
			collectSwiftHelpers(node.NamedChild(i), lang, src, nextPrefix, helpers)
		}
		return
	case "function_declaration":
		hasTestAttr, _ := parseSwiftAttributes(node, lang, src)
		fnName := swiftFuncDeclName(node, lang, src)
		if fnName == "" || hasTestAttr || strings.HasPrefix(fnName, "test") {
			return
		}
		body := findNamedChild(node, lang, "function_body")
		assertions, bodySkips := inspectSwiftTestBody(body, lang, src, prefix, fnName, nil)
		if assertions > 0 || len(bodySkips) > 0 {
			summary := helperSummary{assertions: assertions, skips: len(bodySkips)}
			if fullName := qualifyTestSymbol(prefix, fnName); fullName != "" {
				helpers[fullName] = summary
			}
			if _, exists := helpers[fnName]; !exists {
				helpers[fnName] = summary
			}
		}
		return
	}
	for i := range node.NamedChildCount() {
		collectSwiftHelpers(node.NamedChild(i), lang, src, prefix, helpers)
	}
}

func walkSwiftTestNode(
	node *gotreesitter.Node,
	lang *gotreesitter.Language,
	src []byte,
	prefix string,
	inheritedSkips []int,
	helpers map[string]helperSummary,
	result map[string]testFuncSummary,
	nameCounts map[string]int,
) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration":
		_, attrSkips := parseSwiftAttributes(node, lang, src)
		skips := append(append([]int(nil), inheritedSkips...), attrSkips...)
		nextPrefix := qualifyTestSymbol(prefix, swiftTypeDeclName(node, lang, src))
		for i := range node.NamedChildCount() {
			walkSwiftTestNode(node.NamedChild(i), lang, src, nextPrefix, skips, helpers, result, nameCounts)
		}
		return
	case "function_declaration":
		hasTestAttr, attrSkips := parseSwiftAttributes(node, lang, src)
		fnName := swiftFuncDeclName(node, lang, src)
		if !hasTestAttr && !strings.HasPrefix(fnName, "test") {
			return
		}
		if fullName := qualifyTestSymbol(prefix, fnName); fullName != "" {
			body := findNamedChild(node, lang, "function_body")
			assertions, bodySkips := inspectSwiftTestBody(body, lang, src, prefix, fnName, helpers)
			skips := append(append(append([]int(nil), inheritedSkips...), attrSkips...), bodySkips...)
			registerTestSummary(result, nameCounts, fullName, nodeLine(node), assertions, skips, hashTreeSitterBody(body, lang, src))
		}
		return
	}
	for i := range node.NamedChildCount() {
		walkSwiftTestNode(node.NamedChild(i), lang, src, prefix, inheritedSkips, helpers, result, nameCounts)
	}
}

func swiftTypeDeclName(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	typeName := fieldText(node, "name", lang, src)
	if typeName == "" {
		typeName = firstNamedChildText(node, lang, src, "type_identifier", "user_type", "simple_identifier")
	}
	return typeName
}

func swiftFuncDeclName(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	fnName := fieldText(node, "name", lang, src)
	if fnName == "" {
		fnName = firstNamedChildText(node, lang, src, "simple_identifier")
	}
	return fnName
}

func parseSwiftAttributes(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (hasTest bool, skipLines []int) {
	checkAttr := func(attr *gotreesitter.Node) {
		if attr == nil {
			return
		}
		if firstNamedChildText(attr, lang, src, "user_type", "type_identifier", "simple_identifier") == "Test" {
			hasTest = true
		}
		if swiftAttrHasDisabled(attr, lang, src) {
			skipLines = append(skipLines, nodeLine(attr))
		}
	}
	for i := range node.NamedChildCount() {
		child := node.NamedChild(i)
		if child == nil {
			continue
		}
		if child.Type(lang) == "attribute" {
			checkAttr(child)
		} else if child.Type(lang) == "modifiers" {
			for j := range child.NamedChildCount() {
				if sub := child.NamedChild(j); sub != nil && sub.Type(lang) == "attribute" {
					checkAttr(sub)
				}
			}
		}
	}
	return hasTest, skipLines
}

func swiftAttrHasDisabled(attr *gotreesitter.Node, lang *gotreesitter.Language, src []byte) bool {
	found := false
	var walk func(*gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil || found || isIgnoredSwiftNode(n.Type(lang)) {
			return
		}
		if (n.Type(lang) == "prefix_expression" && strings.TrimSpace(n.Text(src)) == ".disabled") ||
			(n.Type(lang) == "navigation_suffix" && firstNamedChildText(n, lang, src, "simple_identifier") == "disabled") {
			found = true
			return
		}
		for i := range n.NamedChildCount() {
			walk(n.NamedChild(i))
		}
	}
	walk(attr)
	return found
}

func isIgnoredSwiftNode(nt string) bool {
	switch nt {
	case "comment", "multiline_comment", "line_string_literal", "multi_line_string_literal", "raw_str_part":
		return true
	default:
		return false
	}
}

func isSwiftAssertionCallee(callee string) bool {
	if strings.HasPrefix(callee, "XCTAssert") {
		return true
	}
	switch callee {
	case "XCTFail", "XCTUnwrap",
		"precondition", "preconditionFailure",
		"assert", "assertionFailure",
		"fatalError":
		return true
	default:
		return false
	}
}

func isSwiftSkipCallee(callee string) bool {
	return callee == "XCTSkip" || callee == "XCTSkipIf" || callee == "XCTSkipUnless"
}

func lookupSwiftHelper(helpers map[string]helperSummary, prefix, selfName, callee string) (helperSummary, bool) {
	if len(helpers) == 0 || callee == "" || callee == selfName {
		return helperSummary{}, false
	}
	if prefix != "" {
		if h, ok := helpers[qualifyTestSymbol(prefix, callee)]; ok {
			return h, true
		}
	}
	h, ok := helpers[callee]
	return h, ok
}

func inspectSwiftTestBody(
	body *gotreesitter.Node,
	lang *gotreesitter.Language,
	src []byte,
	prefix string,
	selfName string,
	helpers map[string]helperSummary,
) (int, []int) {
	if body == nil {
		return 0, nil
	}
	assertions := 0
	var skipLines []int
	var walk func(*gotreesitter.Node)
	walk = func(node *gotreesitter.Node) {
		if node == nil || isIgnoredSwiftNode(node.Type(lang)) {
			return
		}
		switch node.Type(lang) {
		case "call_expression":
			callee := extractSwiftCalleeName(node, lang, src)
			if isSwiftSkipCallee(callee) {
				skipLines = append(skipLines, nodeLine(node))
			} else if isSwiftAssertionCallee(callee) {
				assertions++
			} else if h, ok := lookupSwiftHelper(helpers, prefix, selfName, callee); ok {
				assertions += h.assertions
				for range h.skips {
					skipLines = append(skipLines, nodeLine(node))
				}
			}
		case "macro_invocation":
			if name := firstNamedChildText(node, lang, src, "simple_identifier"); name == "expect" || name == "require" {
				assertions++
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

func extractSwiftCalleeName(call *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if call == nil || call.NamedChildCount() == 0 {
		return ""
	}
	return extractSwiftCalleeExpr(call.NamedChild(0), lang, src)
}

func extractSwiftCalleeExpr(target *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if target == nil {
		return ""
	}
	switch target.Type(lang) {
	case "simple_identifier":
		return strings.TrimSpace(target.Text(src))
	case "navigation_expression":
		return extractSwiftNavCallee(target, lang, src)
	case "generic_specialization":
		if target.NamedChildCount() > 0 {
			return extractSwiftCalleeExpr(target.NamedChild(0), lang, src)
		}
		return ""
	case "try_expression", "await_expression", "parenthesized_expression":
		return extractSwiftWrappedCallee(target, lang, src)
	default:
		return ""
	}
}

func extractSwiftNavCallee(target *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	for i := target.NamedChildCount() - 1; i >= 0; i-- {
		child := target.NamedChild(i)
		if child == nil || child.Type(lang) != "navigation_suffix" {
			continue
		}
		for j := range child.NamedChildCount() {
			if name := extractSwiftCalleeExpr(child.NamedChild(j), lang, src); name != "" {
				return name
			}
		}
	}
	return ""
}

func extractSwiftWrappedCallee(target *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	for i := range target.NamedChildCount() {
		child := target.NamedChild(i)
		if child == nil || child.Type(lang) == "try_operator" {
			continue
		}
		if name := extractSwiftCalleeExpr(child, lang, src); name != "" {
			return name
		}
	}
	return ""
}
