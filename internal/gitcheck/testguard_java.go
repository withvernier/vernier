package gitcheck

import (
	"slices"
	"strconv"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func analyzeJavaTestSource(filename string, src []byte) (map[string]testFuncSummary, error) {
	result := map[string]testFuncSummary{}
	if len(strings.TrimSpace(string(src))) == 0 {
		return result, nil
	}
	tree, lang, err := parseTreeSitter(langJava, filename, src)
	if err != nil {
		return nil, err
	}
	defer tree.Release()

	walkJavaTestNode(tree.RootNode(), lang, src, "", nil, result, map[string]int{})
	return result, nil
}

func walkJavaTestNode(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string, inheritedSkips []int, result map[string]testFuncSummary, nameCounts map[string]int) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "class_declaration":
		meta := parseJavaAnnotations(node, lang, src)
		skips := append(append([]int(nil), inheritedSkips...), meta.skipLines...)
		nextPrefix := qualifyTestSymbol(prefix, fieldText(node, "name", lang, src))
		for i := range node.NamedChildCount() {
			walkJavaTestNode(node.NamedChild(i), lang, src, nextPrefix, skips, result, nameCounts)
		}
		return
	case "method_declaration":
		meta := parseJavaAnnotations(node, lang, src)
		if !meta.isTest {
			return
		}
		name := qualifyTestSymbol(prefix, fieldText(node, "name", lang, src))
		if name == "" {
			return
		}
		body := node.ChildByFieldName("body", lang)
		assertions, bodySkips := inspectJavaTestBody(body, lang, src)
		if meta.paramCases > 0 {
			assertions = max(assertions, 1) * meta.paramCases
		}
		skips := append(append(append([]int(nil), inheritedSkips...), meta.skipLines...), bodySkips...)
		registerTestSummary(result, nameCounts, name, nodeLine(node), assertions, skips, hashTreeSitterBody(body, lang, src))
		return
	case "field_declaration":
		meta := parseJavaAnnotations(node, lang, src)
		if !meta.isArchTest {
			return
		}
		skips := append(append([]int(nil), inheritedSkips...), meta.skipLines...)
		for i := range node.NamedChildCount() {
			decl := node.NamedChild(i)
			if decl == nil || decl.Type(lang) != "variable_declarator" {
				continue
			}
			if name := qualifyTestSymbol(prefix, fieldText(decl, "name", lang, src)); name != "" {
				val := decl.ChildByFieldName("value", lang)
				registerTestSummary(result, nameCounts, name, nodeLine(node), inspectJavaArchRuleExpr(val, lang, src), skips, hashTreeSitterBody(val, lang, src))
			}
		}
		return
	}
	for i := range node.NamedChildCount() {
		walkJavaTestNode(node.NamedChild(i), lang, src, prefix, inheritedSkips, result, nameCounts)
	}
}

type javaAnnotationMeta struct {
	isTest     bool
	isArchTest bool
	skipLines  []int
	paramCases int
}

func parseJavaAnnotations(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) javaAnnotationMeta {
	var meta javaAnnotationMeta
	for i := range node.NamedChildCount() {
		mods := node.NamedChild(i)
		if mods == nil || mods.Type(lang) != "modifiers" {
			continue
		}
		for j := range mods.NamedChildCount() {
			ann := mods.NamedChild(j)
			if ann == nil {
				continue
			}
			if t := ann.Type(lang); t != "marker_annotation" && t != "annotation" {
				continue
			}
			switch javaAnnotationSimpleName(ann, lang, src) {
			case "Test", "ParameterizedTest", "RepeatedTest", "TestFactory", "TestTemplate":
				meta.isTest = true
			case "ArchTest":
				meta.isTest, meta.isArchTest = true, true
			case "Disabled", "Ignore":
				meta.skipLines = append(meta.skipLines, nodeLine(ann))
			case "EnabledIf":
				if javaAnnotationHasStringBool(ann, lang, src, "false") {
					meta.skipLines = append(meta.skipLines, nodeLine(ann))
				}
			case "DisabledIf":
				if javaAnnotationHasStringBool(ann, lang, src, "true") {
					meta.skipLines = append(meta.skipLines, nodeLine(ann))
				}
			case "ValueSource", "CsvSource":
				meta.paramCases += countJavaParamSourceCases(ann, lang, src)
			}
		}
	}
	return meta
}

func javaAnnotationSimpleName(ann *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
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
	return strings.TrimSpace(raw)
}

func javaAnnotationHasStringBool(ann *gotreesitter.Node, lang *gotreesitter.Language, src []byte, want string) bool {
	args := ann.ChildByFieldName("arguments", lang)
	found := false
	var walk func(*gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil || found {
			return
		}
		if n.Type(lang) == "string_literal" {
			if unq, err := strconv.Unquote(strings.TrimSpace(n.Text(src))); err == nil && strings.EqualFold(strings.TrimSpace(unq), want) {
				found = true
				return
			}
		}
		for i := range n.NamedChildCount() {
			walk(n.NamedChild(i))
		}
	}
	walk(args)
	return found
}

func countJavaParamSourceCases(ann *gotreesitter.Node, lang *gotreesitter.Language, src []byte) int {
	args := ann.ChildByFieldName("arguments", lang)
	if args == nil {
		return 0
	}
	for i := range args.NamedChildCount() {
		child := args.NamedChild(i)
		if child == nil {
			continue
		}
		if child.Type(lang) == "element_value_pair" {
			key := fieldText(child, "key", lang, src)
			val := child.ChildByFieldName("value", lang)
			if key == "textBlock" {
				if n := countJavaTextBlockLines(val, src); n > 0 {
					return n
				}
			}
			if n := countJavaAnnotationValueItems(val, lang); n > 0 {
				return n
			}
			continue
		}
		if n := countJavaAnnotationValueItems(child, lang); n > 0 {
			return n
		}
	}
	return 0
}

func countJavaAnnotationValueItems(val *gotreesitter.Node, lang *gotreesitter.Language) int {
	if val == nil {
		return 0
	}
	switch val.Type(lang) {
	case "element_value_array_initializer", "array_initializer":
		return val.NamedChildCount()
	case "string_literal", "decimal_integer_literal", "decimal_floating_point_literal", "character_literal", "true", "false", "class_literal":
		return 1
	default:
		return 0
	}
}

func countJavaTextBlockLines(val *gotreesitter.Node, src []byte) int {
	if val == nil {
		return 0
	}
	raw := strings.TrimSpace(val.Text(src))
	if !strings.HasPrefix(raw, `"""`) || !strings.HasSuffix(raw, `"""`) || len(raw) < 6 {
		return 0
	}
	count := 0
	for line := range strings.SplitSeq(raw[3:len(raw)-3], "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

func isIgnoredJavaNode(nt string) bool {
	switch nt {
	case "line_comment", "block_comment", "string_literal", "text_block", "character_literal":
		return true
	default:
		return false
	}
}

type javaCallStep struct {
	node *gotreesitter.Node
	name string
	args *gotreesitter.Node
}

func unwindJavaCallChain(inv *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (rootObj string, steps []javaCallStep) {
	for cur := inv; cur != nil && cur.Type(lang) == "method_invocation"; {
		steps = append(steps, javaCallStep{node: cur, name: fieldText(cur, "name", lang, src), args: cur.ChildByFieldName("arguments", lang)})
		obj := cur.ChildByFieldName("object", lang)
		if obj == nil {
			break
		}
		if obj.Type(lang) == "method_invocation" {
			cur = obj
			continue
		}
		rootObj = strings.TrimSpace(obj.Text(src))
		break
	}
	slices.Reverse(steps)
	return rootObj, steps
}

func inspectJavaTestBody(body *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (int, []int) {
	if body == nil {
		return 0, nil
	}
	assertions := 0
	var skipLines []int
	var walk func(*gotreesitter.Node)
	walk = func(node *gotreesitter.Node) {
		if node == nil || isIgnoredJavaNode(node.Type(lang)) {
			return
		}
		if node.Type(lang) == "method_invocation" {
			rootObj, steps := unwindJavaCallChain(node, lang, src)
			chainAsserts, chainSkips := scoreJavaCallChain(rootObj, steps)
			assertions += chainAsserts
			skipLines = append(skipLines, chainSkips...)
			for _, st := range steps {
				if st.args != nil {
					walk(st.args)
				}
			}
			if len(steps) > 0 {
				if obj := steps[0].node.ChildByFieldName("object", lang); obj != nil && obj.Type(lang) != "method_invocation" && obj.Type(lang) != "identifier" && obj.Type(lang) != "field_access" {
					walk(obj)
				}
			}
			return
		}
		for i := range node.NamedChildCount() {
			walk(node.NamedChild(i))
		}
	}
	walk(body)
	slices.Sort(skipLines)
	return assertions, skipLines
}

func scoreJavaCallChain(rootObj string, steps []javaCallStep) (int, []int) {
	if len(steps) == 0 {
		return 0, nil
	}
	first := steps[0]
	if isJavaAssumptionCall(rootObj, first.name) {
		return 0, []int{nodeLine(first.node)}
	}
	if isAssertJRoot(rootObj, first.name) {
		predicates := 0
		for _, st := range steps[1:] {
			if isAssertJPredicate(st.name) {
				predicates++
			}
		}
		return max(1, predicates), nil
	}
	if first.name == "then" && (rootObj == "" || strings.HasSuffix(rootObj, "BDDMockito")) {
		for _, st := range steps[1:] {
			if strings.HasPrefix(st.name, "should") {
				return 1, nil
			}
		}
	}
	count := 0
	for i, st := range steps {
		switch {
		case i == 0 && (st.name == "fail" || st.name == "assertSoftly" || strings.HasPrefix(st.name, "assert") || strings.HasPrefix(st.name, "verify")):
			count++
		case st.name == "andExpect" || st.name == "andExpectAll" || st.name == "check":
			count++
		case i > 0 && strings.HasPrefix(st.name, "verify"):
			count++
		}
	}
	return count, nil
}

func isJavaAssumptionCall(rootObj, name string) bool {
	if !strings.HasPrefix(name, "assume") && name != "assumingThat" {
		return false
	}
	if rootObj == "" {
		return true
	}
	last := rootObj
	if idx := strings.LastIndexByte(last, '.'); idx >= 0 {
		last = last[idx+1:]
	}
	return last == "Assumptions" || last == "Assume"
}

func isAssertJRoot(rootObj, name string) bool {
	return strings.HasPrefix(name, "assertThat") || (strings.HasSuffix(rootObj, "BDDAssertions") && strings.HasPrefix(name, "then"))
}

func isAssertJPredicate(name string) bool {
	switch name {
	case "as", "describedAs", "withFailMessage", "overridingErrorMessage",
		"extracting", "filteredOn", "flatExtracting", "usingRecursiveComparison",
		"ignoringFields", "ignoringCollectionOrder", "asString", "asList", "asInstanceOf":
		return false
	}
	for _, prefix := range []string{
		"is", "has", "contains", "doesNot", "startsWith", "endsWith",
		"matches", "satisfies", "allMatch", "anyMatch", "noneMatch",
		"allSatisfy", "anySatisfy", "noneSatisfy", "throws", "withMessage",
		"withCause", "withRootCause", "withStackTraceContaining",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func inspectJavaArchRuleExpr(expr *gotreesitter.Node, lang *gotreesitter.Language, src []byte) int {
	if expr == nil {
		return 0
	}
	count := 0
	var walk func(*gotreesitter.Node)
	walk = func(node *gotreesitter.Node) {
		if node == nil || isIgnoredJavaNode(node.Type(lang)) {
			return
		}
		if node.Type(lang) == "method_invocation" {
			switch fieldText(node, "name", lang, src) {
			case "should", "check", "mayOnlyBeAccessedByLayers", "mayNotBeAccessedByAnyLayer",
				"mayOnlyAccessLayers", "mayNotAccessAnyLayer", "beFreeOfCycles",
				"dependOnClassesThat", "onlyDependOnClassesThat", "onlyBeAccessed",
				"haveSimpleNameEndingWith", "beAnnotatedWith", "notBeAnnotatedWith":
				count++
			}
		}
		for i := range node.NamedChildCount() {
			walk(node.NamedChild(i))
		}
	}
	walk(expr)
	return max(1, count)
}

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
