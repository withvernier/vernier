package reflexion

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

func (c *reflexionCollector) extractGoHTTPConsumers(
	rel, fromComp string,
	file *ast.File,
	ctx goHTTPContext,
	providerPos map[token.Pos]bool,
) {
	visited := make(map[token.Pos]bool)

	var scanScope func(body ast.Node)
	scanScope = func(body ast.Node) {
		if body == nil {
			return
		}
		scopeHasSSE := scopeContainsSSE(body, ctx.sseAliases)
		defaultSig := "http"
		if scopeHasSSE {
			defaultSig = "sse"
		}

		var walk func(n ast.Node, sig string)
		walk = func(n ast.Node, sig string) {
			if n == nil {
				return
			}
			switch node := n.(type) {
			case *ast.ImportSpec, *ast.StructType:
				return
			case *ast.FuncLit:
				// Nested closure gets its own SSE scope.
				scanScope(node.Body)
				return
			case *ast.CaseClause:
				// Skip case pattern expressions (e.g. case "/api/state":), inspect body.
				for _, st := range node.Body {
					walk(st, sig)
				}
				return
			case *ast.KeyValueExpr:
				// Skip map/struct keys (e.g. allowlist map[string]bool{"/api/state": true}), inspect value.
				walk(node.Value, sig)
				return
			case *ast.BinaryExpr:
				if node.Op == token.EQL || node.Op == token.NEQ {
					// Skip path equality checks in auth/routing middleware.
					return
				}
				if node.Op == token.ADD {
					if visited[node.Pos()] {
						return
					}
					if route := extractConcatRoute(node, providerPos, visited); route != "" {
						c.recordConsumer(fromComp, rel, route, sig)
						return
					}
				}
				walk(node.X, sig)
				walk(node.Y, sig)
				return
			case *ast.CallExpr:
				if isIgnoredConsumerCall(node, ctx.httpAlias, ctx.humaAlias) {
					return
				}
				callSig := sig
				if isDirectSSECall(node, ctx.sseAliases) {
					callSig = "sse"
				}
				walk(node.Fun, sig)
				for _, arg := range node.Args {
					walk(arg, callSig)
				}
				return
			case *ast.BasicLit:
				if node.Kind != token.STRING || providerPos[node.Pos()] || visited[node.Pos()] {
					return
				}
				val, err := strconv.Unquote(node.Value)
				if err != nil {
					return
				}
				if route := normalizeRouteTemplate(val); route != "" {
					c.recordConsumer(fromComp, rel, route, sig)
				}
				return
			}

			ast.Inspect(n, func(child ast.Node) bool {
				if child == nil || child == n {
					return true
				}
				switch child.(type) {
				case *ast.ImportSpec, *ast.StructType, *ast.FuncLit, *ast.CaseClause, *ast.KeyValueExpr, *ast.BinaryExpr, *ast.CallExpr, *ast.BasicLit:
					walk(child, sig)
					return false
				}
				return true
			})
		}

		walk(body, defaultSig)
	}

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			scanScope(d.Body)
		case *ast.GenDecl:
			scanGoPackageInitializers(d, scanScope)
		}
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
		switch node := n.(type) {
		case *ast.BasicLit:
			if node.Kind == token.STRING {
				if val, err := strconv.Unquote(node.Value); err == nil {
					if strings.EqualFold(strings.TrimSpace(val), "text/event-stream") {
						found = true
						return false
					}
				}
			}
		case *ast.SelectorExpr:
			if id, ok := node.X.(*ast.Ident); ok && sseAliases[id.Name] {
				found = true
				return false
			}
		}
		return true
	})
	return found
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

func isIgnoredConsumerCall(call *ast.CallExpr, httpAlias, humaAlias string) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		switch fn.Name {
		case "writeSecurityError", "panic", "println", "print":
			return true
		}
	case *ast.SelectorExpr:
		selName := fn.Sel.Name
		if id, ok := fn.X.(*ast.Ident); ok {
			pkg := id.Name
			switch pkg {
			case "strings":
				switch selName {
				case "HasPrefix", "HasSuffix", "Contains", "TrimPrefix", "TrimSuffix",
					"EqualFold", "Cut", "CutPrefix", "CutSuffix", "Index", "Split", "Replace", "ReplaceAll":
					return true
				}
			case "bytes":
				switch selName {
				case "HasPrefix", "HasSuffix", "Contains", "TrimPrefix", "TrimSuffix",
					"Equal", "EqualFold", "Cut", "CutPrefix", "CutSuffix", "Index", "Split", "Replace", "ReplaceAll":
					return true
				}
			case "path", "filepath":
				switch selName {
				case "Match", "Base", "Dir", "Clean", "Join", "Rel":
					return true
				}
			case "errors":
				if selName == "New" {
					return true
				}
			case "fmt":
				switch selName {
				case "Errorf", "Print", "Println", "Printf", "Fprint", "Fprintln", "Fprintf":
					return true
				}
			case "log", "slog":
				return true
			case "httptest", "regexp":
				return true
			case httpAlias:
				if selName == "Error" {
					return true
				}
			case humaAlias:
				if strings.HasPrefix(selName, "Error") {
					return true
				}
			}
		}
		// Common logger receiver methods.
		if id, ok := fn.X.(*ast.Ident); ok {
			lower := strings.ToLower(id.Name)
			if lower == "logger" || strings.HasSuffix(lower, "log") || strings.HasSuffix(lower, "logger") {
				switch selName {
				case "Debug", "Debugf", "Info", "Infof", "Warn", "Warnf", "Error", "Errorf",
					"Print", "Printf", "Println", "Fatal", "Fatalf", "Log", "Logf":
					return true
				}
			}
		}
	}
	return false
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
