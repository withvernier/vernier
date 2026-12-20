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

	walkSwiftTestNode(tree.RootNode(), lang, src, "", nil, result, map[string]int{})
	return result, nil
}

func walkSwiftTestNode(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, inheritedSkips []int, result map[string]testFuncSummary, nameCounts map[string]int) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration":
		_, attrSkips := parseSwiftAttributes(node, lang, src)
		skips := append(append([]int(nil), inheritedSkips...), attrSkips...)
		typeName := fieldText(node, "name", lang, src)
		if typeName == "" {
			typeName = firstNamedChildText(node, lang, src, "type_identifier", "user_type", "simple_identifier")
		}
		nextPrefix := qualifyTestSymbol(prefix, typeName)
		for i := range node.NamedChildCount() {
			walkSwiftTestNode(node.NamedChild(i), lang, src, nextPrefix, skips, result, nameCounts)
		}
		return
	case "function_declaration":
		hasTestAttr, attrSkips := parseSwiftAttributes(node, lang, src)
		fnName := fieldText(node, "name", lang, src)
		if fnName == "" {
			fnName = firstNamedChildText(node, lang, src, "simple_identifier")
		}
		if !hasTestAttr && !strings.HasPrefix(fnName, "test") {
			return
		}
		if fullName := qualifyTestSymbol(prefix, fnName); fullName != "" {
			body := findNamedChild(node, lang, "function_body")
			assertions, bodySkips := inspectSwiftTestBody(body, lang, src)
			skips := append(append(append([]int(nil), inheritedSkips...), attrSkips...), bodySkips...)
			registerTestSummary(result, nameCounts, fullName, nodeLine(node), assertions, skips, hashTreeSitterBody(body, lang, src))
		}
		return
	}
	for i := range node.NamedChildCount() {
		walkSwiftTestNode(node.NamedChild(i), lang, src, prefix, inheritedSkips, result, nameCounts)
	}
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

func inspectSwiftTestBody(body *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (int, []int) {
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
			if callee == "XCTSkip" || callee == "XCTSkipIf" || callee == "XCTSkipUnless" {
				skipLines = append(skipLines, nodeLine(node))
			} else if strings.HasPrefix(callee, "XCTAssert") || callee == "XCTFail" || callee == "XCTUnwrap" {
				assertions++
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
	target := call.NamedChild(0)
	if target == nil {
		return ""
	}
	if target.Type(lang) == "simple_identifier" {
		return strings.TrimSpace(target.Text(src))
	}
	if target.Type(lang) == "navigation_expression" {
		for i := target.NamedChildCount() - 1; i >= 0; i-- {
			if child := target.NamedChild(i); child != nil && child.Type(lang) == "navigation_suffix" {
				return firstNamedChildText(child, lang, src, "simple_identifier")
			}
		}
	}
	return ""
}
