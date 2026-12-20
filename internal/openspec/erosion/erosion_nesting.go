package erosion

import (
	"go/ast"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// goFuncNesting returns the maximum control-flow nesting depth inside a Go function.
// Chained else-if branches do not increment depth beyond the enclosing if statement.
func goFuncNesting(fn *ast.FuncDecl) int {
	if fn == nil || fn.Body == nil {
		return 0
	}
	maxDepth := 0
	walkGoNesting(fn.Body, 0, &maxDepth)
	return maxDepth
}

func walkGoNesting(node ast.Node, depth int, maxDepth *int) {
	if node == nil {
		return
	}
	switch n := node.(type) {
	case *ast.IfStmt:
		next := depth + 1
		if next > *maxDepth {
			*maxDepth = next
		}
		walkGoNesting(n.Init, depth, maxDepth)
		walkGoNesting(n.Cond, depth, maxDepth)
		walkGoNesting(n.Body, next, maxDepth)
		if elseIf, ok := n.Else.(*ast.IfStmt); ok {
			walkGoNesting(elseIf, depth, maxDepth)
		} else {
			walkGoNesting(n.Else, next, maxDepth)
		}
		return
	case *ast.ForStmt:
		next := depth + 1
		if next > *maxDepth {
			*maxDepth = next
		}
		walkGoNesting(n.Init, depth, maxDepth)
		walkGoNesting(n.Cond, depth, maxDepth)
		walkGoNesting(n.Post, depth, maxDepth)
		walkGoNesting(n.Body, next, maxDepth)
		return
	case *ast.RangeStmt:
		next := depth + 1
		if next > *maxDepth {
			*maxDepth = next
		}
		walkGoNesting(n.X, depth, maxDepth)
		walkGoNesting(n.Body, next, maxDepth)
		return
	case *ast.SwitchStmt:
		next := depth + 1
		if next > *maxDepth {
			*maxDepth = next
		}
		walkGoNesting(n.Init, depth, maxDepth)
		walkGoNesting(n.Tag, depth, maxDepth)
		walkGoNesting(n.Body, next, maxDepth)
		return
	case *ast.TypeSwitchStmt:
		next := depth + 1
		if next > *maxDepth {
			*maxDepth = next
		}
		walkGoNesting(n.Init, depth, maxDepth)
		walkGoNesting(n.Assign, depth, maxDepth)
		walkGoNesting(n.Body, next, maxDepth)
		return
	case *ast.SelectStmt:
		next := depth + 1
		if next > *maxDepth {
			*maxDepth = next
		}
		walkGoNesting(n.Body, next, maxDepth)
		return
	}

	ast.Inspect(node, func(child ast.Node) bool {
		if child == nil || child == node {
			return true
		}
		switch child.(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			walkGoNesting(child, depth, maxDepth)
			return false
		}
		return true
	})
}

// treeSitterFuncNesting returns the maximum control-flow nesting depth inside a
// tree-sitter function AST node across supported polyglot languages.
func treeSitterFuncNesting(fnNode *gotreesitter.Node, grammar *gotreesitter.Language, lang string) int {
	if fnNode == nil || grammar == nil {
		return 0
	}
	maxDepth := 0
	for i := range fnNode.NamedChildCount() {
		walkTreeSitterNesting(fnNode.NamedChild(i), grammar, lang, 0, &maxDepth)
	}
	return maxDepth
}

func walkTreeSitterNesting(node *gotreesitter.Node, grammar *gotreesitter.Language, lang string, depth int, maxDepth *int) {
	if node == nil {
		return
	}
	nodeType := node.Type(grammar)
	if isControlFlowNode(lang, nodeType) {
		next := depth + 1
		if next > *maxDepth {
			*maxDepth = next
		}
		if isIfNode(nodeType) {
			walkTreeSitterIfChildren(node, grammar, lang, depth, next, maxDepth)
			return
		}
		for i := range node.NamedChildCount() {
			walkTreeSitterNesting(node.NamedChild(i), grammar, lang, next, maxDepth)
		}
		return
	}
	for i := range node.NamedChildCount() {
		walkTreeSitterNesting(node.NamedChild(i), grammar, lang, depth, maxDepth)
	}
}

func walkTreeSitterIfChildren(ifNode *gotreesitter.Node, grammar *gotreesitter.Language, lang string, parentDepth, bodyDepth int, maxDepth *int) {
	alt := ifNode.ChildByFieldName("alternative", grammar)
	cond := ifNode.ChildByFieldName("condition", grammar)
	for i := range ifNode.NamedChildCount() {
		child := ifNode.NamedChild(i)
		if child == nil {
			continue
		}
		if child == cond {
			walkTreeSitterNesting(child, grammar, lang, parentDepth, maxDepth)
			continue
		}
		if elseIf := unwrapElseIfNode(child, alt, grammar, lang); elseIf != nil {
			walkTreeSitterNesting(elseIf, grammar, lang, parentDepth, maxDepth)
			continue
		}
		walkTreeSitterNesting(child, grammar, lang, bodyDepth, maxDepth)
	}
}

func unwrapElseIfNode(child, alt *gotreesitter.Node, grammar *gotreesitter.Language, lang string) *gotreesitter.Node {
	childType := child.Type(grammar)
	if childType == "else_clause" {
		if child.NamedChildCount() == 1 {
			only := child.NamedChild(0)
			if only != nil && isIfNode(only.Type(grammar)) {
				return only
			}
		}
		return nil
	}
	if isIfNode(childType) && (child == alt || lang == "swift" || lang == "kotlin") {
		return child
	}
	if lang == "kotlin" && childType == "control_structure_body" && child.NamedChildCount() == 1 {
		only := child.NamedChild(0)
		if only != nil && isIfNode(only.Type(grammar)) {
			return only
		}
	}
	return nil
}

func isIfNode(nodeType string) bool {
	return nodeType == "if_statement" || nodeType == "if_expression"
}

func isControlFlowNode(lang, nodeType string) bool {
	switch lang {
	case "ts", "tsx", "js", "jsx":
		switch nodeType {
		case "if_statement", "for_statement", "for_in_statement",
			"while_statement", "do_statement", "switch_statement",
			"try_statement", "with_statement":
			return true
		}
	case "python":
		switch nodeType {
		case "if_statement", "for_statement", "while_statement",
			"try_statement", "with_statement", "match_statement":
			return true
		}
	case "java":
		switch nodeType {
		case "if_statement", "for_statement", "enhanced_for_statement",
			"while_statement", "do_statement", "switch_statement",
			"switch_expression", "try_statement", "try_with_resources_statement",
			"synchronized_statement":
			return true
		}
	case "kotlin":
		switch nodeType {
		case "if_expression", "for_statement", "while_statement",
			"do_while_statement", "when_expression", "try_expression":
			return true
		}
	case "swift":
		switch nodeType {
		case "if_statement", "guard_statement", "for_statement",
			"while_statement", "repeat_while_statement", "switch_statement",
			"do_statement":
			return true
		}
	case "rust":
		switch nodeType {
		case "if_expression", "for_expression", "while_expression",
			"loop_expression", "match_expression":
			return true
		}
	}
	return false
}
