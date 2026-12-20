package reflexion

import (
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

type tsASTSignals struct {
	imports     []tsImport
	httpRoutes  []string
	sseRoutes   []string
	bridgeProvs []string
}

func (c *reflexionCollector) analyzeTSFile(rel, fromComp string, lang langast.Language) {
	data, tree, grammar := c.parseSource(rel, fromComp, lang)
	if tree == nil {
		return
	}
	defer tree.Release()

	isOrvalAPI := strings.HasPrefix(rel, "api/") || strings.Contains(rel, "/api/")
	c.tsGraph[rel] = &tsModule{partial: tree.RootNode().HasError()}
	var sigs tsASTSignals
	walkTSReflexionNode(tree.RootNode(), grammar, data, isOrvalAPI, &sigs)

	for _, spec := range sigs.imports {
		c.recordTSImportSpec(rel, fromComp, spec)
	}
	for _, route := range sigs.sseRoutes {
		c.recordConsumer(fromComp, rel, route, "sse")
	}
	for _, route := range sigs.httpRoutes {
		c.recordConsumer(fromComp, rel, route, "http")
	}
	for _, ch := range sigs.bridgeProvs {
		c.recordBridgeProvider(fromComp, rel, ch)
	}
}

func isSkippedJSBundle(rel string, data []byte) bool {
	lower := strings.ToLower(rel)
	return strings.HasSuffix(lower, ".min.js") ||
		strings.HasSuffix(lower, ".min.mjs") ||
		strings.HasSuffix(lower, ".min.cjs") ||
		langast.IsMinifiedJS(data)
}

func (c *reflexionCollector) recordTSImportSpec(rel, from string, imp tsImport) {
	res := c.tsResolver.Resolve(rel, imp.spec)
	var to string
	sample := res.Candidate
	switch {
	case res.File != "":
		to = MatchComponentPrefix(c.prefixes, res.File)
	case res.Package != "":
		to = MatchComponentPrefix(c.prefixes, res.Package)
		sample = "package " + res.Package
	case res.Candidate != "":
		to = matchTSComponent(c.prefixes, res.Candidate)
	}
	if res.File == "" && res.Package == "" && (res.Candidate != "" || strings.HasPrefix(imp.spec, "#") || strings.HasPrefix(imp.spec, ".")) {
		c.gap(from, rel, "unresolved_local_import")
	}
	if !imp.dynamic {
		imp.target = res.File
		imp.pair = edgeKey{from, to}
		mod := c.tsGraph[rel]
		if res.File != "" || res.Package != "" || res.Candidate != "" || strings.HasPrefix(imp.spec, "#") || strings.HasPrefix(imp.spec, ".") {
			mod.links = append(mod.links, imp)
		}
	}
	c.record(from, to, "ts_import", rel+" -> "+sample)
	if to != "" && to != from {
		targetPath := res.File
		if targetPath == "" {
			targetPath = res.Candidate
		}
		if targetPath != "" {
			c.checkTSInternalLeak(rel, from, targetPath, to)
		}
	}
}

func walkTSReflexionNode(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, isOrvalAPI bool, out *tsASTSignals) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "import_statement", "export_statement":
		if source := node.ChildByFieldName("source", lang); source != nil {
			if spec, ok := tsUnquoteStaticString(source, lang, src); ok && spec != "" {
				out.imports = append(out.imports, tsImport{spec: spec, line: int(node.StartPoint().Row) + 1, types: tsTypesOnly(node, lang)})
			}
		}
	case "call_expression":
		extractTSCallSignals(node, lang, src, out)
	case "new_expression":
		extractTSNewSignals(node, lang, src, out)
	case "return_statement":
		if isOrvalAPI {
			extractTSOrvalReturnRoutes(node, lang, src, out)
		}
	case "assignment_expression":
		if ch := extractTSWindowBridgeAssignment(node, lang, src); ch != "" {
			out.bridgeProvs = append(out.bridgeProvs, ch)
		}
	}
	for i := range node.NamedChildCount() {
		walkTSReflexionNode(node.NamedChild(i), lang, src, isOrvalAPI, out)
	}
}

func extractTSCallSignals(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *tsASTSignals) {
	fnNode := node.ChildByFieldName("function", lang)
	argsNode := node.ChildByFieldName("arguments", lang)
	if fnNode == nil || argsNode == nil {
		return
	}
	firstArg := firstTSArg(argsNode, lang)
	fnType := fnNode.Type(lang)
	fnText := strings.TrimSpace(fnNode.Text(src))

	// Dynamic import("...") and require("...").
	if fnType == "import" || fnText == "import" || (fnType == "identifier" && fnText == "require") {
		if spec, ok := tsUnquoteStaticString(firstArg, lang, src); ok && spec != "" {
			out.imports = append(out.imports, tsImport{spec: spec, dynamic: true})
		}
		return
	}

	// fetch(...) and deskFetch(...) HTTP consumers.
	callee := tsCalleeShortName(fnNode, lang, src)
	if callee == "fetch" || callee == "deskFetch" {
		if raw := tsExtractRouteTemplate(firstArg, lang, src); raw != "" {
			if route := normalizeRouteTemplate(raw); route != "" {
				out.httpRoutes = append(out.httpRoutes, route)
			}
		}
		return
	}

	// WKWebView bridge: window.webkit?.messageHandlers?.<channel>?.postMessage(...)
	if ch := extractTSWKMessageHandlerCall(fnNode, lang, src); ch != "" {
		out.bridgeProvs = append(out.bridgeProvs, "wk:"+ch)
	}
}

func extractTSNewSignals(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *tsASTSignals) {
	ctor := node.ChildByFieldName("constructor", lang)
	args := node.ChildByFieldName("arguments", lang)
	if ctor == nil || args == nil {
		return
	}
	if tsCalleeShortName(ctor, lang, src) != "EventSource" {
		return
	}
	if raw := tsExtractRouteTemplate(firstTSArg(args, lang), lang, src); raw != "" {
		if route := normalizeRouteTemplate(raw); route != "" {
			out.sseRoutes = append(out.sseRoutes, route)
		}
	}
}

func extractTSOrvalReturnRoutes(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, out *tsASTSignals) {
	if node.NamedChildCount() == 0 {
		return
	}
	expr := unwrapTSParens(node.NamedChild(0), lang)
	if expr == nil {
		return
	}
	addRoute := func(n *gotreesitter.Node) {
		if raw := tsExtractRouteTemplate(unwrapTSParens(n, lang), lang, src); raw != "" {
			if route := normalizeRouteTemplate(raw); route != "" {
				out.httpRoutes = append(out.httpRoutes, route)
			}
		}
	}
	if expr.Type(lang) == "ternary_expression" {
		addRoute(expr.ChildByFieldName("consequence", lang))
		addRoute(expr.ChildByFieldName("alternative", lang))
		return
	}
	addRoute(expr)
}

func extractTSWindowBridgeAssignment(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	left := unwrapTSParens(node.ChildByFieldName("left", lang), lang)
	if left == nil || left.Type(lang) != "member_expression" {
		return ""
	}
	obj := strings.TrimSpace(langast.FieldText(left, "object", lang, src))
	prop := strings.TrimSpace(langast.FieldText(left, "property", lang, src))
	if (obj == "window" || obj == "globalThis") && isIdentToken(prop) {
		return "window." + prop
	}
	return ""
}

func extractTSWKMessageHandlerCall(fnNode *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if fnNode == nil || fnNode.Type(lang) != "member_expression" {
		return ""
	}
	if strings.TrimSpace(langast.FieldText(fnNode, "property", lang, src)) != "postMessage" {
		return ""
	}
	parent := fnNode.ChildByFieldName("object", lang)
	if parent == nil || parent.Type(lang) != "member_expression" {
		return ""
	}
	channel := strings.TrimSpace(langast.FieldText(parent, "property", lang, src))
	grand := parent.ChildByFieldName("object", lang)
	if !isIdentToken(channel) || grand == nil {
		return ""
	}
	if strings.TrimSpace(langast.FieldText(grand, "property", lang, src)) == "messageHandlers" {
		return channel
	}
	return ""
}

func firstTSArg(argsNode *gotreesitter.Node, lang *gotreesitter.Language) *gotreesitter.Node {
	if argsNode == nil {
		return nil
	}
	for i := range argsNode.NamedChildCount() {
		ch := argsNode.NamedChild(i)
		if ch != nil && ch.Type(lang) != "comment" {
			return unwrapTSParens(ch, lang)
		}
	}
	return nil
}

func unwrapTSParens(node *gotreesitter.Node, lang *gotreesitter.Language) *gotreesitter.Node {
	for node != nil && node.Type(lang) == "parenthesized_expression" && node.NamedChildCount() > 0 {
		node = node.NamedChild(0)
	}
	return node
}

func tsCalleeShortName(fnNode *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if fnNode == nil {
		return ""
	}
	switch fnNode.Type(lang) {
	case "identifier":
		return strings.TrimSpace(fnNode.Text(src))
	case "member_expression":
		return strings.TrimSpace(langast.FieldText(fnNode, "property", lang, src))
	default:
		return ""
	}
}

func tsUnquoteStaticString(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (string, bool) {
	if node == nil {
		return "", false
	}
	switch node.Type(lang) {
	case "string":
		return unquoteASTString(node.Text(src))
	case "template_string":
		raw := strings.TrimSpace(node.Text(src))
		if len(raw) >= 2 && raw[0] == '`' && raw[len(raw)-1] == '`' && !strings.Contains(raw, "${") {
			return raw[1 : len(raw)-1], true
		}
	}
	return "", false
}

func tsExtractRouteTemplate(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if node == nil {
		return ""
	}
	switch node.Type(lang) {
	case "string":
		if s, ok := unquoteASTString(node.Text(src)); ok {
			return s
		}
	case "template_string":
		raw := strings.TrimSpace(node.Text(src))
		if len(raw) >= 2 && raw[0] == '`' && raw[len(raw)-1] == '`' {
			return raw[1 : len(raw)-1]
		}
	case "binary_expression":
		op := node.ChildByFieldName("operator", lang)
		if op == nil || strings.TrimSpace(op.Text(src)) != "+" {
			return ""
		}
		left := tsExtractRouteTemplate(unwrapTSParens(node.ChildByFieldName("left", lang), lang), lang, src)
		right := tsExtractRouteTemplate(unwrapTSParens(node.ChildByFieldName("right", lang), lang), lang, src)
		if left == "" && right == "" {
			return ""
		}
		if left == "" {
			if strings.HasPrefix(right, "/") {
				return right
			}
			return "*" + right
		}
		if right == "" {
			return left + "*"
		}
		return left + right
	}
	return ""
}

func matchTSComponent(prefixes []ComponentPrefix, resolved string) string {
	if comp := MatchComponentPrefix(prefixes, resolved); comp != "" {
		return comp
	}
	base := resolved
	for _, ext := range []string{".js", ".mjs", ".cjs"} {
		if trimmed, ok := strings.CutSuffix(resolved, ext); ok {
			base = trimmed
			break
		}
	}
	for _, suffix := range []string{".ts", ".tsx", ".js", ".jsx", "/index.ts", "/index.tsx", "/index.js", "/index.jsx"} {
		if comp := MatchComponentPrefix(prefixes, base+suffix); comp != "" {
			return comp
		}
	}
	return ""
}

// A mixed clause is one value import, even when some specifiers are type-only.
func tsTypesOnly(n *gotreesitter.Node, lang *gotreesitter.Language) bool {
	found := false
	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		switch child.Type(lang) {
		case "type":
			return true
		case "identifier", "namespace_import", "namespace_export":
			return false
		case "import_clause", "named_imports", "export_clause", "import_specifier", "export_specifier":
			if !tsTypesOnly(child, lang) {
				return false
			}
			found = true
		}
	}
	return found
}
