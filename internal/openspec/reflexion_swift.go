package openspec

import (
	"path"
	"strconv"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

type topicConsumer struct {
	comp, file, topic string
}

type bridgeConsumer struct {
	comp, file, channel string
}

type swiftFileRecord struct {
	rel     string
	comp    string
	imports []string
}

func (c *reflexionCollector) indexSwiftFile(rel, fromComp string) {
	data, tree, grammar := c.parseSource(rel, fromComp, langast.LangSwift)
	if tree == nil {
		return
	}
	defer tree.Release()
	c.registerSwiftModulesForFile(rel, fromComp)

	rec := swiftFileRecord{rel: rel, comp: fromComp}
	hasWebKit := false
	walkSwiftNode(tree.RootNode(), grammar, data, &rec, &hasWebKit, func(route string) {
		c.recordConsumer(fromComp, rel, route, "http")
	}, func(channel string) {
		c.recordBridgeConsumer(fromComp, rel, channel)
	})
	c.swiftFiles = append(c.swiftFiles, rec)
}

func (c *reflexionCollector) registerSwiftModulesForFile(rel, comp string) {
	if comp == "" {
		return
	}
	// SwiftPM convention: .../Sources/<ModuleName>/...
	parts := strings.Split(rel, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "Sources" && i+2 < len(parts) && isIdentToken(parts[i+1]) {
			c.swiftModules[parts[i+1]] = comp
		}
	}
	// Also map the component's matched code directory basename when it is a valid module identifier.
	for _, cp := range c.prefixes {
		if cp.component != comp {
			continue
		}
		if rel == cp.prefix || strings.HasPrefix(rel, cp.prefix+"/") {
			base := path.Base(cp.prefix)
			if isIdentToken(base) && base != "Sources" && base != "src" {
				if _, exists := c.swiftModules[base]; !exists {
					c.swiftModules[base] = comp
				}
			}
		}
	}
}

func (c *reflexionCollector) resolveSwiftPass2() {
	for _, f := range c.swiftFiles {
		for _, mod := range f.imports {
			if toComp := c.swiftModules[mod]; toComp != "" && toComp != f.comp {
				c.record(f.comp, toComp, "swift_import", f.rel+" -> "+mod)
			}
		}
	}
}

func walkSwiftNode(
	node *gotreesitter.Node,
	lang *gotreesitter.Language,
	src []byte,
	rec *swiftFileRecord,
	hasWebKit *bool,
	onRoute func(string),
	onBridge func(string),
) {
	if node == nil {
		return
	}
	switch node.Type(lang) {
	case "comment", "multiline_comment":
		return
	case "import_declaration":
		if mod := extractSwiftImportModule(node, lang, src); mod != "" {
			if mod == "WebKit" {
				*hasWebKit = true
			}
			rec.imports = append(rec.imports, mod)
		}
		return
	case "line_string_literal", "multi_line_string_literal":
		if route := extractSwiftHTTPRoute(node.Text(src)); route != "" {
			onRoute(route)
		}
	case "call_expression":
		extractSwiftBridgeCall(node, lang, src, *hasWebKit, onBridge)
	}
	for i := range node.NamedChildCount() {
		walkSwiftNode(node.NamedChild(i), lang, src, rec, hasWebKit, onRoute, onBridge)
	}
}

func extractSwiftImportModule(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	for i := range node.NamedChildCount() {
		ch := node.NamedChild(i)
		if ch == nil {
			continue
		}
		if ch.Type(lang) == "identifier" {
			raw := strings.TrimSpace(ch.Text(src))
			if first, _, ok := strings.Cut(raw, "."); ok {
				raw = strings.TrimSpace(first)
			}
			if isIdentToken(raw) {
				return raw
			}
		}
	}
	return ""
}

func extractSwiftHTTPRoute(raw string) string {
	s := stripSwiftStringQuotes(raw)
	if s == "" || (!strings.Contains(s, "/api/") && !strings.Contains(s, "/mcp") && !strings.Contains(s, "/files/")) {
		return ""
	}
	// Replace Swift string interpolation \(...) with * before route normalization.
	normalized := replaceSwiftInterpolations(s)
	// Strip leading "*" produced by "\(baseURL)/api/state".
	if strings.HasPrefix(normalized, "*/") {
		normalized = normalized[1:]
	}
	return normalizeRouteTemplate(normalized)
}

func extractSwiftBridgeCall(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, hasWebKit bool, onBridge func(string)) {
	if node.NamedChildCount() < 2 {
		return
	}
	callee := strings.TrimSpace(node.NamedChild(0).Text(src))
	if strings.HasSuffix(callee, ".evaluateJavaScript") || callee == "evaluateJavaScript" {
		for _, lit := range collectSwiftStringLiterals(node, lang, src) {
			for _, sym := range extractWindowBridgeSymbols(lit) {
				onBridge("window." + sym)
			}
		}
		return
	}
	if (strings.HasSuffix(callee, ".add") || strings.HasSuffix(callee, ".addScriptMessageHandler")) &&
		(hasWebKit || strings.Contains(strings.ToLower(callee), "contentcontroller") || strings.Contains(strings.ToLower(callee), "ucc")) {
		if ch := extractSwiftNamedStringArg(node, lang, src, "name"); ch != "" {
			onBridge("wk:" + ch)
		}
	}
}

func collectSwiftStringLiterals(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	var out []string
	var walk func(*gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		t := n.Type(lang)
		if t == "line_string_literal" || t == "multi_line_string_literal" {
			if s := stripSwiftStringQuotes(n.Text(src)); s != "" {
				out = append(out, s)
			}
			return
		}
		for i := range n.NamedChildCount() {
			walk(n.NamedChild(i))
		}
	}
	walk(node)
	return out
}

func extractSwiftNamedStringArg(callNode *gotreesitter.Node, lang *gotreesitter.Language, src []byte, label string) string {
	var found string
	var walk func(*gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil || found != "" {
			return
		}
		if n.Type(lang) == "value_argument" && n.NamedChildCount() >= 2 {
			lbl := strings.TrimSpace(n.NamedChild(0).Text(src))
			if lbl == label {
				valNode := n.NamedChild(n.NamedChildCount() - 1)
				if valNode != nil && (valNode.Type(lang) == "line_string_literal" || valNode.Type(lang) == "multi_line_string_literal") {
					s := stripSwiftStringQuotes(valNode.Text(src))
					if s != "" && !strings.Contains(s, `\(`) && isIdentToken(s) {
						found = s
						return
					}
				}
			}
		}
		for i := range n.NamedChildCount() {
			walk(n.NamedChild(i))
		}
	}
	walk(callNode)
	return found
}

func stripSwiftStringQuotes(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, `"""`) && strings.HasSuffix(s, `"""`) && len(s) >= 6 {
		return s[3 : len(s)-3]
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return ""
}

func replaceSwiftInterpolations(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '(' {
			depth := 1
			i += 2
			for i < len(s) && depth > 0 {
				switch s[i] {
				case '(':
					depth++
				case ')':
					depth--
				}
				i++
			}
			b.WriteByte('*')
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func extractWindowBridgeSymbols(js string) []string {
	const prefix = "window."
	var out []string
	seen := make(map[string]bool)
	for offset := 0; offset < len(js); {
		idx := strings.Index(js[offset:], prefix)
		if idx < 0 {
			break
		}
		start := offset + idx + len(prefix)
		end := start
		for end < len(js) && isIdentChar(js[end]) {
			end++
		}
		if end > start {
			sym := js[start:end]
			if sym != "webkit" && sym != "location" && sym != "document" && !seen[sym] {
				seen[sym] = true
				out = append(out, sym)
			}
		}
		offset = end
	}
	return out
}

// --- Shared Polyglot AST, Messaging, and Bridge Helpers ---

func unquoteASTString(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != s[len(s)-1] {
		return "", false
	}
	if s[0] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u, true
		}
		return s[1 : len(s)-1], true
	}
	if s[0] == '\'' {
		inner := strings.ReplaceAll(s[1:len(s)-1], `\'`, `'`)
		return strings.ReplaceAll(inner, `\\`, `\`), true
	}
	return "", false
}

func isIdentChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') || ch == '_' || ch == '$'
}

func isIdentToken(s string) bool {
	if s == "" || (s[0] >= '0' && s[0] <= '9') {
		return false
	}
	for i := range len(s) {
		if !isIdentChar(s[i]) {
			return false
		}
	}
	return true
}

func isCapitalizedIdent(s string) bool {
	return len(s) > 0 && s[0] >= 'A' && s[0] <= 'Z'
}

func stringInSlice(v string, list []string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func firstNamedChildTextByTypes(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, types ...string) string {
	if node == nil {
		return ""
	}
	for i := range node.NamedChildCount() {
		if ch := node.NamedChild(i); ch != nil && stringInSlice(ch.Type(lang), types) {
			return strings.TrimSpace(ch.Text(src))
		}
	}
	return ""
}

func normalizeMessagingTopic(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n\"'`;()") {
		return ""
	}
	return s
}

func recordKeyedProvider(store map[string]map[string]string, comps map[string]bool, comp, rel, key string) {
	if comp == "" || key == "" {
		return
	}
	comps[comp] = true
	if store[key] == nil {
		store[key] = make(map[string]string)
	}
	if prev, ok := store[key][comp]; !ok || rel < prev {
		store[key][comp] = rel
	}
}

func (c *reflexionCollector) recordMessagingProvider(comp, rel, topic string) {
	recordKeyedProvider(c.messagingProviders, c.messagingProviderComps, comp, rel, topic)
}

func (c *reflexionCollector) recordMessagingConsumer(comp, rel, topic string) {
	if comp != "" && topic != "" {
		c.messagingConsumers = append(c.messagingConsumers, topicConsumer{comp: comp, file: rel, topic: topic})
	}
}

func (c *reflexionCollector) intersectMessaging() {
	for _, mc := range c.messagingConsumers {
		for toComp, provFile := range c.messagingProviders[mc.topic] {
			if toComp != "" && toComp != mc.comp {
				c.record(mc.comp, toComp, "messaging", mc.file+" [topic:"+mc.topic+"] -> "+provFile)
			}
		}
	}
}

func (c *reflexionCollector) recordBridgeProvider(comp, rel, channel string) {
	recordKeyedProvider(c.bridgeProviders, c.bridgeProviderComps, comp, rel, channel)
}

func (c *reflexionCollector) recordBridgeConsumer(comp, rel, channel string) {
	if comp != "" && channel != "" {
		c.bridgeConsumers = append(c.bridgeConsumers, bridgeConsumer{comp: comp, file: rel, channel: channel})
	}
}

func (c *reflexionCollector) intersectBridges() {
	for _, bc := range c.bridgeConsumers {
		for toComp, provFile := range c.bridgeProviders[bc.channel] {
			if toComp != "" && toComp != bc.comp {
				c.record(bc.comp, toComp, "bridge", bc.file+" [bridge:"+bc.channel+"] -> "+provFile)
			}
		}
	}
}
