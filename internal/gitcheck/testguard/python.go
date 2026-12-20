package testguard

import (
	"slices"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func isIgnoredPythonLiteralOrComment(nodeType string) bool {
	switch nodeType {
	case "comment",
		"string", "string_content", "string_start", "string_end", "concatenated_string",
		"integer", "float":
		return true
	default:
		return false
	}
}

func analyzePythonTestSource(filename string, src []byte) (map[string]testFuncSummary, error) {
	result := map[string]testFuncSummary{}
	if len(strings.TrimSpace(string(src))) == 0 {
		return result, nil
	}
	tree, lang, err := parseTreeSitter(langPython, filename, src)
	if err != nil {
		return nil, err
	}
	defer tree.Release()

	nameCounts := map[string]int{}

	var handleFunc func(fnNode *gotreesitter.Node, classPrefix string, extraSkips []int)
	handleFunc = func(fnNode *gotreesitter.Node, classPrefix string, extraSkips []int) {
		nameNode := fnNode.ChildByFieldName("name", lang)
		if nameNode == nil {
			return
		}
		name := nameNode.Text(src)
		if !strings.HasPrefix(name, "test_") {
			return
		}
		fullName := name
		if classPrefix != "" {
			fullName = classPrefix + "." + name
		}
		body := fnNode.ChildByFieldName("body", lang)
		assertions, bodySkips := inspectPythonTestBody(body, lang, src)
		skips := append(append([]int(nil), extraSkips...), bodySkips...)
		bodyHash := hashTreeSitterBody(body, lang, src)
		registerTestSummary(result, nameCounts, fullName, nodeLine(fnNode), assertions, skips, bodyHash)
	}

	var handleClass func(clsNode *gotreesitter.Node, classSkips []int)
	handleClass = func(clsNode *gotreesitter.Node, classSkips []int) {
		nameNode := clsNode.ChildByFieldName("name", lang)
		if nameNode == nil {
			return
		}
		className := nameNode.Text(src)
		if !strings.HasPrefix(className, "Test") && !pythonClassInheritsTestCase(clsNode, lang, src) {
			return
		}
		body := clsNode.ChildByFieldName("body", lang)
		if body == nil {
			return
		}
		for i := range body.NamedChildCount() {
			child := body.NamedChild(i)
			switch child.Type(lang) {
			case "function_definition":
				handleFunc(child, className, classSkips)
			case "decorated_definition":
				defNode, decSkips := unwrapPythonDecorated(child, lang, src)
				if defNode != nil && defNode.Type(lang) == "function_definition" {
					combined := append(append([]int(nil), classSkips...), decSkips...)
					handleFunc(defNode, className, combined)
				}
			}
		}
	}

	root := tree.RootNode()
	for i := range root.NamedChildCount() {
		child := root.NamedChild(i)
		switch child.Type(lang) {
		case "function_definition":
			handleFunc(child, "", nil)
		case "class_definition":
			handleClass(child, nil)
		case "decorated_definition":
			defNode, decSkips := unwrapPythonDecorated(child, lang, src)
			if defNode == nil {
				continue
			}
			switch defNode.Type(lang) {
			case "function_definition":
				handleFunc(defNode, "", decSkips)
			case "class_definition":
				handleClass(defNode, decSkips)
			}
		}
	}

	return result, nil
}

func pythonClassInheritsTestCase(clsNode *gotreesitter.Node, lang *gotreesitter.Language, src []byte) bool {
	supers := clsNode.ChildByFieldName("superclasses", lang)
	if supers == nil {
		return false
	}
	for i := range supers.NamedChildCount() {
		parts := extractPythonAttrChain(supers.NamedChild(i), lang, src)
		if len(parts) > 0 && strings.HasSuffix(parts[len(parts)-1], "TestCase") {
			return true
		}
	}
	return false
}

func unwrapPythonDecorated(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (*gotreesitter.Node, []int) {
	var skipLines []int
	var defNode *gotreesitter.Node
	for i := range node.NamedChildCount() {
		child := node.NamedChild(i)
		switch child.Type(lang) {
		case "decorator":
			if isPythonSkipDecorator(child, lang, src) {
				skipLines = append(skipLines, nodeLine(child))
			}
		case "function_definition", "class_definition":
			defNode = child
		}
	}
	return defNode, skipLines
}

func isPythonSkipDecorator(dec *gotreesitter.Node, lang *gotreesitter.Language, src []byte) bool {
	if dec == nil || dec.NamedChildCount() == 0 {
		return false
	}
	expr := dec.NamedChild(0)
	if expr.Type(lang) == "call" {
		expr = expr.ChildByFieldName("function", lang)
	}
	parts := extractPythonAttrChain(expr, lang, src)
	if len(parts) == 0 {
		return false
	}
	joined := strings.Join(parts, ".")
	switch joined {
	case "pytest.mark.skip", "pytest.mark.skipif",
		"mark.skip", "mark.skipif",
		"unittest.skip", "unittest.skipIf", "unittest.skipUnless",
		"skip", "skipIf", "skipUnless":
		return true
	}
	last := parts[len(parts)-1]
	if last == "skip" || last == "skipif" || last == "skipIf" || last == "skipUnless" {
		return parts[0] == "pytest" || parts[0] == "unittest" || parts[0] == "mark"
	}
	return false
}

func extractPythonAttrChain(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	if node == nil {
		return nil
	}
	switch node.Type(lang) {
	case "identifier":
		return []string{node.Text(src)}
	case "attribute":
		obj := node.ChildByFieldName("object", lang)
		attr := node.ChildByFieldName("attribute", lang)
		if attr == nil {
			return nil
		}
		base := extractPythonAttrChain(obj, lang, src)
		if len(base) == 0 {
			return nil
		}
		return append(base, attr.Text(src))
	default:
		return nil
	}
}

func inspectPythonTestBody(body *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (int, []int) {
	if body == nil {
		return 0, nil
	}
	assertions := 0
	var skipLines []int

	var walk func(node *gotreesitter.Node)
	walk = func(node *gotreesitter.Node) {
		if node == nil {
			return
		}
		nt := node.Type(lang)
		if isIgnoredPythonLiteralOrComment(nt) {
			return
		}
		switch nt {
		case "assert_statement":
			assertions++
		case "call":
			fnNode := node.ChildByFieldName("function", lang)
			parts := extractPythonAttrChain(fnNode, lang, src)
			if isPythonAssertionCall(parts) {
				assertions++
			} else if isPythonSkipCall(parts) {
				skipLines = append(skipLines, nodeLine(node))
			}
		case "raise_statement":
			// Handle bare `raise unittest.SkipTest` or `raise SkipTest` (without call parens).
			for i := range node.NamedChildCount() {
				child := node.NamedChild(i)
				if child.Type(lang) == "call" {
					continue
				}
				parts := extractPythonAttrChain(child, lang, src)
				if isPythonSkipException(parts) {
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

func isPythonAssertionCall(parts []string) bool {
	if len(parts) != 2 {
		return false
	}
	if parts[0] == "self" && strings.HasPrefix(parts[1], "assert") {
		return true
	}
	if parts[0] == "pytest" && (parts[1] == "raises" || parts[1] == "warns" || parts[1] == "fail") {
		return true
	}
	return false
}

func isPythonSkipCall(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	joined := strings.Join(parts, ".")
	switch joined {
	case "pytest.skip", "self.skipTest", "cls.skipTest", "unittest.SkipTest", "SkipTest":
		return true
	default:
		return false
	}
}

func isPythonSkipException(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	joined := strings.Join(parts, ".")
	return joined == "unittest.SkipTest" || joined == "SkipTest"
}
