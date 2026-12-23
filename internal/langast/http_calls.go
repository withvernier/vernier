package langast

import (
	"regexp"
	"strings"

	ts "github.com/odvcencio/gotreesitter"
)

type httpSource struct {
	file     string
	src      []byte
	lang     *ts.Language
	bindings map[string][]httpBinding
}

func (s httpSource) text(n *ts.Node) string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(n.Text(s.src))
}

func (s httpSource) field(n *ts.Node, key string) *ts.Node {
	if n == nil {
		return nil
	}
	return n.ChildByFieldName(key, s.lang)
}

func (s httpSource) prop(n *ts.Node, key string) *ts.Node {
	if n == nil || n.Type(s.lang) != "object" {
		return nil
	}
	return tsObjectProperty(n, key, s.lang, s.src)
}

func tsObjectProperty(node *ts.Node, name string, lang *ts.Language, src []byte) *ts.Node {
	var found *ts.Node
	eachChild(node, func(pair *ts.Node) {
		if strings.Trim(fieldText(pair, "key", lang, src), `"'`) == name {
			found = pair.ChildByFieldName("value", lang)
		}
	})
	return found
}

func (s httpSource) literal(n *ts.Node) string {
	if n == nil || n.Type(s.lang) != "string" {
		return ""
	}
	return strings.Trim(s.text(n), "'\"")
}

func (s httpSource) at(n *ts.Node) HTTPSource {
	return HTTPSource{File: s.file, Line: int(n.StartPoint().Row) + 1}
}

type httpBinding struct {
	start, end uint32
	server     bool
	definition HTTPSource
	value      *ts.Node
}

func (s httpSource) lookup(name string, at *ts.Node) (httpBinding, bool) {
	var best httpBinding
	found := false
	for _, b := range s.bindings[name] {
		if b.start <= at.StartByte() && at.EndByte() <= b.end && (!found || b.end-b.start < best.end-best.start) {
			best, found = b, true
		}
	}
	return best, found
}

func (s httpSource) definition(n *ts.Node) {
	kind := n.Type(s.lang)
	param := kind == "required_parameter" || kind == "optional_parameter"
	if kind != "function_declaration" && kind != "variable_declarator" && !param {
		return
	}
	name := s.text(s.field(n, "name"))
	if param {
		name = s.text(s.field(n, "pattern"))
	}
	if name == "" {
		return
	}
	var b httpBinding
	for parent := n.Parent(); parent != nil; parent = parent.Parent() {
		t := parent.Type(s.lang)
		if t == "program" || t == "statement_block" || (param && (t == "function_declaration" || t == "function_expression" || t == "arrow_function" || t == "method_definition")) {
			b.start, b.end = parent.StartByte(), parent.EndByte()
			break
		}
	}
	b.server = strings.Contains(s.text(s.field(n, "type")), "FastifyInstance")
	if kind == "variable_declarator" {
		val := s.field(n, "value")
		ctor := strings.ToLower(s.text(s.field(val, "function")))
		b.server = b.server || ctor == "fastify"
		if parent := n.Parent(); parent != nil && parent.Type(s.lang) == "lexical_declaration" && strings.HasPrefix(s.text(parent), "const") {
			b.value = val
		}
		n = val
	}
	if n != nil && (kind == "function_declaration" || n.Type(s.lang) == "arrow_function" || n.Type(s.lang) == "function_expression") {
		b.definition = s.at(n)
		b.definition.Symbol = name
		b.definition.Response = s.response(n)
	}
	s.bindings[name] = append(s.bindings[name], b)
}

func (s httpSource) response(n *ts.Node) string {
	typ := strings.TrimSpace(strings.TrimPrefix(s.text(s.field(n, "return_type")), ":"))
	if len(typ) > 200 {
		return ""
	}
	return typ
}

func (s httpSource) handler(n *ts.Node) HTTPSource {
	if n == nil {
		return HTTPSource{}
	}
	if n.Type(s.lang) == "identifier" {
		if b, ok := s.lookup(s.text(n), n); ok && b.definition.File != "" {
			return b.definition
		}
	}
	d := s.at(n)
	d.Symbol = "inline"
	if n.Type(s.lang) == "identifier" || n.Type(s.lang) == "member_expression" {
		d.Symbol = s.text(n)
	}
	d.Response = s.response(n)
	return d
}

var httpSubstitution = regexp.MustCompile(`\$\{[^{}]+\}`)
var httpReply = regexp.MustCompile(`\bReply\s*:\s*([A-Za-z_$][\w.$]*(?:\[\])?)\s*[,;}]`)

func (s httpSource) firstArg(n *ts.Node) *ts.Node {
	args := s.field(n, "arguments")
	if args == nil {
		return nil
	}
	var first *ts.Node
	eachChild(args, func(arg *ts.Node) {
		if first == nil && arg.Type(s.lang) != "comment" {
			first = arg
		}
	})
	return first
}

func (s httpSource) path(n *ts.Node, server bool) string {
	return s.pathDepth(n, server, 0)
}

func (s httpSource) pathDepth(n *ts.Node, server bool, depth int) string {
	if n == nil || depth > 4 {
		return ""
	}
	switch n.Type(s.lang) {
	case "parenthesized_expression":
		if n.NamedChildCount() > 0 {
			return s.pathDepth(n.NamedChild(0), server, depth+1)
		}
		return ""
	case "call_expression":
		if !server && s.text(s.field(n, "function")) == "resolveDeskUrl" {
			return s.pathDepth(s.firstArg(n), server, depth+1)
		}
		return ""
	case "identifier":
		if !server {
			if b, ok := s.lookup(s.text(n), n); ok && b.value != nil && b.value.EndByte() < n.StartByte() {
				return s.pathDepth(b.value, server, depth+1)
			}
		}
		return ""
	}
	raw := s.literal(n)
	if n.Type(s.lang) == "template_string" {
		raw = strings.Trim(s.text(n), "`")
		if strings.Contains(raw, "${") {
			if server {
				return ""
			}
			raw = httpSubstitution.ReplaceAllString(raw, ":param")
			raw, _, _ = strings.Cut(raw, "?")
			raw, _, _ = strings.Cut(raw, "#")
			if strings.Contains(raw, "${") {
				return ""
			}
		}
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return ""
	}
	if !server {
		raw, _, _ = strings.Cut(raw, "?")
		raw, _, _ = strings.Cut(raw, "#")
	}
	return raw
}

func hasShorthandMethod(opts *ts.Node, g *ts.Language, src []byte) bool {
	unknown := false
	eachChild(opts, func(n *ts.Node) {
		if n.Type(g) == "shorthand_property_identifier" && n.Text(src) == "method" {
			unknown = true
		}
		if n.Type(g) == "pair" && strings.HasPrefix(fieldText(n, "key", g, src), "[") {
			unknown = true
		}
	})
	return unknown
}

func (s httpSource) testName(n *ts.Node) string {
	for parent := n.Parent(); parent != nil; parent = parent.Parent() {
		if parent.Type(s.lang) != "call_expression" {
			continue
		}
		name := s.text(s.field(parent, "function"))
		if name != "it" && name != "test" {
			continue
		}
		if args := s.field(parent, "arguments"); args != nil && args.NamedChildCount() > 0 {
			return s.literal(args.NamedChild(0))
		}
	}
	return ""
}

func (s httpSource) call(n *ts.Node) (HTTPCall, bool) {
	fn, args := s.field(n, "function"), s.field(n, "arguments")
	if fn == nil || args == nil || args.NamedChildCount() == 0 {
		return HTTPCall{}, false
	}
	var params []*ts.Node
	eachChild(args, func(arg *ts.Node) {
		if arg.Type(s.lang) != "comment" {
			params = append(params, arg)
		}
	})
	if len(params) == 0 {
		return HTTPCall{}, false
	}
	first, last := params[0], params[len(params)-1]
	obj := s.text(s.field(fn, "object"))
	verb := s.text(s.field(fn, "property"))
	method := strings.ToUpper(verb)
	binding, bound := s.lookup(obj, n)
	server := binding.server || (!bound && obj == "fastify")
	path := first
	var handler *ts.Node
	switch {
	case s.text(fn) == "fetch" || s.text(fn) == "$fetch" || s.text(fn) == "deskFetch":
		method = "GET"
		if len(params) > 1 {
			opts := params[1]
			if strings.Contains(s.text(opts), "...") || hasShorthandMethod(opts, s.lang, s.src) {
				method = ""
			} else if m := s.prop(opts, "method"); m != nil {
				method = strings.ToUpper(s.literal(m))
			} else if opts.Type(s.lang) != "object" {
				method = ""
			}
		}
	case verb == "inject" && (server || obj == "app" || obj == "server"):
		server = false
		method = strings.ToUpper(s.literal(s.prop(first, "method")))
		path = s.prop(first, "url")
	case server && verb == "route":
		method = strings.ToUpper(s.literal(s.prop(first, "method")))
		path = s.prop(first, "url")
		handler = s.prop(first, "handler")
	case server && HTTPMethod(method) && len(params) > 1:
		handler = last
	case !bound && (obj == "app" || obj == "server" || obj == "router") && HTTPMethod(method) && len(params) > 1:
		src := s.at(fn)
		src.Symbol = s.text(fn)
		return HTTPCall{Server: true, Method: method, Source: src}, true
	case !server && HTTPMethod(method) && (obj == "axios" || obj == "client" || obj == "api" || obj == "http" || obj == "request"):
	default:
		return HTTPCall{}, false
	}
	c := HTTPCall{Method: method, Path: s.path(path, server), Server: server, Source: s.at(n)}
	c.Source.Symbol = s.text(fn)
	if HTTPTestFile(s.file) {
		if name := s.testName(n); name != "" {
			c.Source.Symbol = name
		}
	}
	if server {
		d := s.handler(handler)
		if m := httpReply.FindStringSubmatch(s.text(s.field(n, "type_arguments"))); m != nil {
			c.Source.Response = m[1]
		}
		if d.File != "" {
			c.Handler = &d
		}
	} else {
		c.Source.Response = strings.TrimSuffix(strings.TrimPrefix(s.text(s.field(n, "type_arguments")), "<"), ">")
	}
	return c, true
}

func readHTTPCalls(file string, src []byte) ([]HTTPCall, bool, error) {
	tree, g, err := parseTolerant(DetectByPath(file), src)
	if err != nil {
		return nil, false, err
	}
	defer tree.Release()
	s := httpSource{file, src, g, map[string][]httpBinding{}}
	var calls []*ts.Node
	var visit func(*ts.Node)
	visit = func(n *ts.Node) {
		s.definition(n)
		if n.Type(g) == "call_expression" {
			calls = append(calls, n)
		}
		eachChild(n, visit)
	}
	root := tree.RootNode()
	visit(root)
	var out []HTTPCall
	for _, n := range calls {
		if c, ok := s.call(n); ok {
			out = append(out, c)
		}
	}
	return out, root.HasErrorOrMissing(), nil
}
