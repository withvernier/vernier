package erosion

import (
	"go/ast"
	"go/token"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

const metricFuncCognitiveComplexity = "func_cognitive_complexity"

// goFuncCognitiveComplexity returns the SonarSource-compatible cognitive
// complexity score for a Go function declaration.
func goFuncCognitiveComplexity(fn *ast.FuncDecl) int {
	if fn == nil || fn.Body == nil {
		return 0
	}
	w := goComplexityWalker{}
	if fn.Name != nil {
		w.fnName = fn.Name.Name
	}
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		w.hasRecv = true
		if len(fn.Recv.List[0].Names) > 0 {
			w.recvName = fn.Recv.List[0].Names[0].Name
		}
	}
	w.walk(fn.Body, 0)
	if w.recursive {
		w.score++
	}
	return w.score
}

type goComplexityWalker struct {
	fnName    string
	recvName  string
	hasRecv   bool
	score     int
	recursive bool
}

func (w *goComplexityWalker) walk(node ast.Node, nesting int) {
	if node == nil {
		return
	}
	switch n := node.(type) {
	case *ast.IfStmt:
		w.walkIf(n, nesting, false)
		return
	case *ast.ForStmt:
		w.walkBlockLoop(nesting, n.Body, n.Init, n.Cond, n.Post)
		return
	case *ast.RangeStmt:
		w.walkBlockLoop(nesting, n.Body, n.Key, n.Value, n.X)
		return
	case *ast.SwitchStmt:
		w.walkBlockLoop(nesting, n.Body, n.Init, n.Tag)
		return
	case *ast.TypeSwitchStmt:
		w.walkBlockLoop(nesting, n.Body, n.Init, n.Assign)
		return
	case *ast.SelectStmt:
		w.walkBlockLoop(nesting, n.Body)
		return
	case *ast.BranchStmt:
		if n.Tok == token.GOTO || ((n.Tok == token.BREAK || n.Tok == token.CONTINUE) && n.Label != nil) {
			w.score++
		}
		return
	case *ast.FuncLit:
		if n.Body != nil {
			w.walk(n.Body, nesting+1)
		}
		return
	case *ast.BinaryExpr:
		if n.Op == token.LAND || n.Op == token.LOR {
			var lastOp token.Token
			w.walkLogical(n, nesting, &lastOp)
			return
		}
	case *ast.CallExpr:
		if w.isDirectRecursiveCall(n) {
			w.recursive = true
		}
	}
	w.walkChildren(node, nesting)
}

func (w *goComplexityWalker) walkBlockLoop(nesting int, body *ast.BlockStmt, headers ...ast.Node) {
	w.score += 1 + nesting
	for _, h := range headers {
		w.walk(h, nesting)
	}
	if body != nil {
		w.walk(body, nesting+1)
	}
}

func (w *goComplexityWalker) walkChildren(node ast.Node, nesting int) {
	ast.Inspect(node, func(child ast.Node) bool {
		if child == nil || child == node {
			return true
		}
		switch c := child.(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt, *ast.BranchStmt, *ast.FuncLit, *ast.CallExpr:
			w.walk(child, nesting)
			return false
		case *ast.BinaryExpr:
			if c.Op == token.LAND || c.Op == token.LOR {
				w.walk(child, nesting)
				return false
			}
		}
		return true
	})
}

func (w *goComplexityWalker) walkIf(n *ast.IfStmt, nesting int, isElseIf bool) {
	if isElseIf {
		w.score++
	} else {
		w.score += 1 + nesting
	}
	w.walk(n.Init, nesting)
	w.walk(n.Cond, nesting)
	if n.Body != nil {
		w.walk(n.Body, nesting+1)
	}
	if n.Else == nil {
		return
	}
	if elseIf, ok := n.Else.(*ast.IfStmt); ok {
		w.walkIf(elseIf, nesting, true)
		return
	}
	w.score++
	w.walk(n.Else, nesting+1)
}

func (w *goComplexityWalker) walkLogical(expr ast.Expr, nesting int, lastOp *token.Token) {
	if expr == nil {
		return
	}
	if paren, ok := expr.(*ast.ParenExpr); ok {
		w.walkLogical(paren.X, nesting, lastOp)
		return
	}
	if be, ok := expr.(*ast.BinaryExpr); ok && (be.Op == token.LAND || be.Op == token.LOR) {
		w.walkLogical(be.X, nesting, lastOp)
		if *lastOp != be.Op {
			w.score++
			*lastOp = be.Op
		}
		w.walkLogical(be.Y, nesting, lastOp)
		return
	}
	w.walk(expr, nesting)
}

func (w *goComplexityWalker) isDirectRecursiveCall(call *ast.CallExpr) bool {
	if w.fnName == "" {
		return false
	}
	fun := call.Fun
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = f.X
	case *ast.IndexListExpr:
		fun = f.X
	}
	if !w.hasRecv {
		ident, ok := fun.(*ast.Ident)
		return ok && ident.Name == w.fnName
	}
	if w.recvName == "" {
		return false
	}
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != w.fnName {
		return false
	}
	recv, ok := sel.X.(*ast.Ident)
	return ok && recv.Name == w.recvName
}

// treeSitterFuncCognitiveComplexity returns the SonarSource-compatible cognitive
// complexity score for a tree-sitter function AST node.
func treeSitterFuncCognitiveComplexity(fnNode *gotreesitter.Node, grammar *gotreesitter.Language, src []byte, lang string) int {
	if fnNode == nil || grammar == nil {
		return 0
	}
	fnName, isMethod := treeSitterFuncIdentity(fnNode, grammar, src)
	w := tsComplexityWalker{
		grammar:  grammar,
		src:      src,
		lang:     lang,
		fnName:   fnName,
		isMethod: isMethod,
	}
	for i := range fnNode.NamedChildCount() {
		w.walk(fnNode.NamedChild(i), 0)
	}
	if w.recursive {
		w.score++
	}
	return w.score
}

func treeSitterFuncIdentity(fnNode *gotreesitter.Node, grammar *gotreesitter.Language, src []byte) (string, bool) {
	nodeType := fnNode.Type(grammar)
	isMethod := nodeType == "method_definition" || nodeType == "method_declaration"
	name := langast.FieldText(fnNode, "name", grammar, src)
	if name != "" {
		return name, isMethod
	}
	if parent := fnNode.Parent(); parent != nil {
		switch parent.Type(grammar) {
		case "variable_declarator":
			return langast.FieldText(parent, "name", grammar, src), false
		case "public_field_definition", "field_definition":
			return langast.FieldText(parent, "name", grammar, src), true
		}
	}
	return "", isMethod
}

type tsComplexityWalker struct {
	grammar   *gotreesitter.Language
	src       []byte
	lang      string
	fnName    string
	isMethod  bool
	score     int
	recursive bool
}

func (w *tsComplexityWalker) walk(node *gotreesitter.Node, nesting int) {
	if node == nil {
		return
	}
	nodeType := node.Type(w.grammar)
	switch {
	case isIfNode(nodeType):
		w.walkIf(node, nesting, false)
		return
	case nodeType == "elif_clause":
		w.score++
		w.walkConditionAndBody(node, nesting)
		return
	case isComplexityBranchNode(nodeType) || nodeType == "ternary_expression" || nodeType == "conditional_expression":
		w.score += 1 + nesting
		w.walkConditionAndBody(node, nesting)
		return
	case nodeType == "break_statement" || nodeType == "continue_statement":
		if node.NamedChildCount() > 0 {
			w.score++
		}
		return
	case isNestedFuncNode(nodeType):
		w.walkChildren(node, nesting+1)
		return
	case w.logicalOp(node, nodeType) != "":
		lastOp := ""
		w.walkLogical(node, nesting, &lastOp)
		return
	case nodeType == "call_expression":
		if w.isDirectRecursiveCall(node) {
			w.recursive = true
		}
	}
	w.walkChildren(node, nesting)
}

func (w *tsComplexityWalker) walkChildren(node *gotreesitter.Node, nesting int) {
	for i := range node.NamedChildCount() {
		w.walk(node.NamedChild(i), nesting)
	}
}

func (w *tsComplexityWalker) walkConditionAndBody(node *gotreesitter.Node, nesting int) {
	cond := node.ChildByFieldName("condition", w.grammar)
	body := node.ChildByFieldName("body", w.grammar)
	for i := range node.NamedChildCount() {
		child := node.NamedChild(i)
		if child == nil {
			continue
		}
		if child == cond || (body != nil && child != body) {
			w.walk(child, nesting)
			continue
		}
		w.walk(child, nesting+1)
	}
}

func (w *tsComplexityWalker) walkIf(ifNode *gotreesitter.Node, nesting int, isElseIf bool) {
	if isElseIf {
		w.score++
	} else {
		w.score += 1 + nesting
	}
	alt := ifNode.ChildByFieldName("alternative", w.grammar)
	cond := ifNode.ChildByFieldName("condition", w.grammar)
	for i := range ifNode.NamedChildCount() {
		child := ifNode.NamedChild(i)
		if child == nil {
			continue
		}
		if child == cond {
			w.walk(child, nesting)
			continue
		}
		if elseIf := unwrapElseIfNode(child, alt, w.grammar, w.lang); elseIf != nil {
			w.walkIf(elseIf, nesting, true)
			continue
		}
		if child.Type(w.grammar) == "else_clause" {
			w.score++
			w.walkChildren(child, nesting+1)
			continue
		}
		if child.Type(w.grammar) == "elif_clause" {
			w.walk(child, nesting)
			continue
		}
		w.walk(child, nesting+1)
	}
}

func (w *tsComplexityWalker) walkLogical(node *gotreesitter.Node, nesting int, lastOp *string) {
	if node == nil {
		return
	}
	nodeType := node.Type(w.grammar)
	if nodeType == "parenthesized_expression" && node.NamedChildCount() == 1 {
		w.walkLogical(node.NamedChild(0), nesting, lastOp)
		return
	}
	if op := w.logicalOp(node, nodeType); op != "" {
		w.walkLogical(node.ChildByFieldName("left", w.grammar), nesting, lastOp)
		if *lastOp != op {
			w.score++
			*lastOp = op
		}
		w.walkLogical(node.ChildByFieldName("right", w.grammar), nesting, lastOp)
		return
	}
	w.walk(node, nesting)
}

func (w *tsComplexityWalker) logicalOp(node *gotreesitter.Node, nodeType string) string {
	switch nodeType {
	case "binary_expression":
		op := langast.FieldText(node, "operator", w.grammar, w.src)
		if op == "&&" || op == "||" {
			return op
		}
	case "boolean_operator":
		op := langast.FieldText(node, "operator", w.grammar, w.src)
		if op == "and" || op == "or" {
			return op
		}
	}
	return ""
}

func (w *tsComplexityWalker) isDirectRecursiveCall(call *gotreesitter.Node) bool {
	if w.fnName == "" {
		return false
	}
	callee := call.ChildByFieldName("function", w.grammar)
	if callee == nil {
		return false
	}
	switch callee.Type(w.grammar) {
	case "identifier":
		return !w.isMethod && callee.Text(w.src) == w.fnName
	case "member_expression":
		if !w.isMethod {
			return false
		}
		obj := callee.ChildByFieldName("object", w.grammar)
		prop := callee.ChildByFieldName("property", w.grammar)
		return obj != nil && prop != nil && obj.Text(w.src) == "this" && prop.Text(w.src) == w.fnName
	}
	return false
}

func isComplexityBranchNode(nodeType string) bool {
	switch nodeType {
	case "for_statement", "for_in_statement", "enhanced_for_statement",
		"while_statement", "do_statement", "do_while_statement", "repeat_while_statement",
		"for_expression", "while_expression", "loop_expression",
		"switch_statement", "switch_expression", "match_statement", "match_expression", "when_expression",
		"catch_clause", "except_clause", "catch_block":
		return true
	}
	return false
}

func isNestedFuncNode(nodeType string) bool {
	switch nodeType {
	case "arrow_function", "function_expression", "function_declaration",
		"generator_function", "generator_function_declaration",
		"lambda", "lambda_expression", "closure_expression":
		return true
	}
	return false
}
