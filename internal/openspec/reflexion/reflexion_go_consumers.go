package reflexion

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

type goHTTPConsumerScanner struct {
	collector   *reflexionCollector
	rel         string
	fromComp    string
	ctx         goHTTPContext
	providerPos map[token.Pos]bool
	visited     map[token.Pos]bool
}

func (c *reflexionCollector) extractGoHTTPConsumers(
	rel, fromComp string,
	file *ast.File,
	ctx goHTTPContext,
	providerPos map[token.Pos]bool,
) {
	scanner := &goHTTPConsumerScanner{
		collector:   c,
		rel:         rel,
		fromComp:    fromComp,
		ctx:         ctx,
		providerPos: providerPos,
		visited:     make(map[token.Pos]bool),
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			scanner.scanScope(d.Body)
		case *ast.GenDecl:
			scanGoPackageInitializers(d, scanner.scanScope)
		}
	}
}

func (s *goHTTPConsumerScanner) scanScope(body ast.Node) {
	if body == nil {
		return
	}
	defaultSig := "http"
	if scopeContainsSSE(body, s.ctx.sseAliases) {
		defaultSig = "sse"
	}
	s.walk(body, defaultSig)
}

func (s *goHTTPConsumerScanner) walk(n ast.Node, sig string) {
	if n == nil {
		return
	}
	if s.handleSpecialNode(n, sig) {
		return
	}
	ast.Inspect(n, func(child ast.Node) bool {
		if child == nil || child == n {
			return true
		}
		if isSpecialConsumerNode(child) {
			s.walk(child, sig)
			return false
		}
		return true
	})
}

func isSpecialConsumerNode(n ast.Node) bool {
	switch n.(type) {
	case *ast.ImportSpec, *ast.StructType, *ast.FuncLit, *ast.CaseClause,
		*ast.KeyValueExpr, *ast.BinaryExpr, *ast.CallExpr, *ast.BasicLit:
		return true
	default:
		return false
	}
}

func (s *goHTTPConsumerScanner) handleSpecialNode(n ast.Node, sig string) bool {
	switch node := n.(type) {
	case *ast.ImportSpec, *ast.StructType:
		return true
	case *ast.FuncLit:
		// Nested closure gets its own SSE scope.
		s.scanScope(node.Body)
		return true
	case *ast.CaseClause:
		// Skip case pattern expressions (e.g. case "/api/state":), inspect body.
		for _, st := range node.Body {
			s.walk(st, sig)
		}
		return true
	case *ast.KeyValueExpr:
		// Skip map/struct keys (e.g. allowlist map[string]bool{"/api/state": true}), inspect value.
		s.walk(node.Value, sig)
		return true
	case *ast.BinaryExpr:
		s.walkBinaryExpr(node, sig)
		return true
	case *ast.CallExpr:
		s.walkCallExpr(node, sig)
		return true
	case *ast.BasicLit:
		s.walkBasicLit(node, sig)
		return true
	default:
		return false
	}
}

func (s *goHTTPConsumerScanner) walkBinaryExpr(node *ast.BinaryExpr, sig string) {
	if node.Op == token.EQL || node.Op == token.NEQ {
		// Skip path equality checks in auth/routing middleware.
		return
	}
	if node.Op == token.ADD {
		if s.visited[node.Pos()] {
			return
		}
		if route := extractConcatRoute(node, s.providerPos, s.visited); route != "" {
			s.collector.recordConsumer(s.fromComp, s.rel, route, sig)
			return
		}
	}
	s.walk(node.X, sig)
	s.walk(node.Y, sig)
}

func (s *goHTTPConsumerScanner) walkCallExpr(node *ast.CallExpr, sig string) {
	if isIgnoredConsumerCall(node, s.ctx.httpAlias, s.ctx.humaAlias) {
		return
	}
	callSig := sig
	if isDirectSSECall(node, s.ctx.sseAliases) {
		callSig = "sse"
	}
	s.walk(node.Fun, sig)
	for _, arg := range node.Args {
		s.walk(arg, callSig)
	}
}

func (s *goHTTPConsumerScanner) walkBasicLit(node *ast.BasicLit, sig string) {
	if node.Kind != token.STRING || s.providerPos[node.Pos()] || s.visited[node.Pos()] {
		return
	}
	val, err := strconv.Unquote(node.Value)
	if err != nil {
		return
	}
	if route := normalizeRouteTemplate(val); route != "" {
		s.collector.recordConsumer(s.fromComp, s.rel, route, sig)
	}
}

func scanGoPackageInitializers(d *ast.GenDecl, scanScope func(ast.Node)) {
	// At package level, only inspect CallExpr initializers (e.g. var _ = http.Get(...)),
	// ignoring static route/allowlist tables or error message vars.
	for _, spec := range d.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, val := range vs.Values {
			if call, ok := val.(*ast.CallExpr); ok {
				scanScope(call)
			} else if fnLit, ok := val.(*ast.FuncLit); ok {
				scanScope(fnLit.Body)
			}
		}
	}
}

func scopeContainsSSE(root ast.Node, sseAliases map[string]bool) bool {
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil || found {
			return false
		}
		if n != root {
			if _, isFn := n.(*ast.FuncLit); isFn {
				return false
			}
		}
		if nodeMatchesSSE(n, sseAliases) {
			found = true
			return false
		}
		return true
	})
	return found
}

func nodeMatchesSSE(n ast.Node, sseAliases map[string]bool) bool {
	switch node := n.(type) {
	case *ast.BasicLit:
		_, val, ok := stringLitValue(node)
		return ok && strings.EqualFold(strings.TrimSpace(val), "text/event-stream")
	case *ast.SelectorExpr:
		id, ok := node.X.(*ast.Ident)
		return ok && sseAliases[id.Name]
	default:
		return false
	}
}

func isDirectSSECall(call *ast.CallExpr, sseAliases map[string]bool) bool {
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		if id, ok := fn.X.(*ast.Ident); ok && sseAliases[id.Name] {
			return true
		}
		lower := strings.ToLower(fn.Sel.Name)
		return strings.Contains(lower, "eventsource") || strings.Contains(lower, "sse")
	case *ast.Ident:
		lower := strings.ToLower(fn.Name)
		return strings.Contains(lower, "eventsource") || strings.Contains(lower, "sse")
	default:
		return false
	}
}

var (
	ignoredConsumerIdentCalls = map[string]bool{
		"writeSecurityError": true,
		"panic":              true,
		"println":            true,
		"print":              true,
	}
	ignoredStringsCalls = map[string]bool{
		"HasPrefix": true, "HasSuffix": true, "Contains": true, "TrimPrefix": true, "TrimSuffix": true,
		"EqualFold": true, "Cut": true, "CutPrefix": true, "CutSuffix": true, "Index": true,
		"Split": true, "Replace": true, "ReplaceAll": true,
	}
	ignoredBytesCalls = map[string]bool{
		"HasPrefix": true, "HasSuffix": true, "Contains": true, "TrimPrefix": true, "TrimSuffix": true,
		"Equal": true, "EqualFold": true, "Cut": true, "CutPrefix": true, "CutSuffix": true,
		"Index": true, "Split": true, "Replace": true, "ReplaceAll": true,
	}
	ignoredPathCalls = map[string]bool{
		"Match": true, "Base": true, "Dir": true, "Clean": true, "Join": true, "Rel": true,
	}
	ignoredFmtCalls = map[string]bool{
		"Errorf": true, "Print": true, "Println": true, "Printf": true,
		"Fprint": true, "Fprintln": true, "Fprintf": true,
	}
	ignoredLoggerMethods = map[string]bool{
		"Debug": true, "Debugf": true, "Info": true, "Infof": true, "Warn": true, "Warnf": true,
		"Error": true, "Errorf": true, "Print": true, "Printf": true, "Println": true,
		"Fatal": true, "Fatalf": true, "Log": true, "Logf": true,
	}
)

func isIgnoredConsumerCall(call *ast.CallExpr, httpAlias, humaAlias string) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return ignoredConsumerIdentCalls[fn.Name]
	case *ast.SelectorExpr:
		id, ok := fn.X.(*ast.Ident)
		if !ok {
			return false
		}
		return isIgnoredPackageCall(id.Name, fn.Sel.Name, httpAlias, humaAlias) ||
			isIgnoredLoggerCall(id.Name, fn.Sel.Name)
	default:
		return false
	}
}

func isIgnoredPackageCall(pkg, selName, httpAlias, humaAlias string) bool {
	switch pkg {
	case "strings":
		return ignoredStringsCalls[selName]
	case "bytes":
		return ignoredBytesCalls[selName]
	case "path", "filepath":
		return ignoredPathCalls[selName]
	case "errors":
		return selName == "New"
	case "fmt":
		return ignoredFmtCalls[selName]
	case "log", "slog", "httptest", "regexp":
		return true
	case httpAlias:
		return selName == "Error"
	case humaAlias:
		return strings.HasPrefix(selName, "Error")
	default:
		return false
	}
}

func isIgnoredLoggerCall(receiver, selName string) bool {
	lower := strings.ToLower(receiver)
	if lower != "logger" && !strings.HasSuffix(lower, "log") && !strings.HasSuffix(lower, "logger") {
		return false
	}
	return ignoredLoggerMethods[selName]
}

func stringLitValue(expr ast.Expr) (*ast.BasicLit, string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return nil, "", false
	}
	val, err := strconv.Unquote(lit.Value)
	if err != nil {
		return nil, "", false
	}
	return lit, val, true
}

func extractConcatRoute(expr *ast.BinaryExpr, providerPos, visited map[token.Pos]bool) string {
	type part struct {
		isLit bool
		val   string
	}
	var parts []part
	var flatten func(ast.Expr)
	flatten = func(e ast.Expr) {
		if b, ok := e.(*ast.BinaryExpr); ok && b.Op == token.ADD {
			visited[b.Pos()] = true
			flatten(b.X)
			flatten(b.Y)
			return
		}
		if lit, val, ok := stringLitValue(e); ok {
			visited[lit.Pos()] = true
			if !providerPos[lit.Pos()] {
				parts = append(parts, part{isLit: true, val: val})
				return
			}
		}
		parts = append(parts, part{})
	}
	flatten(expr)

	var b strings.Builder
	started := false
	for _, p := range parts {
		if !started {
			if !p.isLit {
				continue
			}
			if hasRoutePrefixOrURL(p.val) {
				b.WriteString(p.val)
				started = true
			}
			continue
		}
		if p.isLit {
			b.WriteString(p.val)
		} else {
			b.WriteByte('*')
		}
	}
	return normalizeRouteTemplate(b.String())
}

func hasRoutePrefixOrURL(v string) bool {
	if strings.HasPrefix(v, "/api/") || v == "/mcp" || strings.HasPrefix(v, "/mcp/") || strings.HasPrefix(v, "/files/") {
		return true
	}
	if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
		return strings.Contains(v, "/api/") || strings.Contains(v, "/mcp") || strings.Contains(v, "/files/")
	}
	return false
}
