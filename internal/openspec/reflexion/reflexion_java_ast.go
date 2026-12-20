package reflexion

import (
	"net/url"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"

	"vernier/internal/langast"
)

type javaAnnotationInfo struct {
	name string
	node *gotreesitter.Node
}

func extractJavaAnnotations(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []javaAnnotationInfo {
	var out []javaAnnotationInfo
	for i := range node.NamedChildCount() {
		ch := node.NamedChild(i)
		if ch == nil || ch.Type(lang) != "modifiers" {
			continue
		}
		for j := range ch.NamedChildCount() {
			ann := ch.NamedChild(j)
			if ann == nil {
				continue
			}
			if t := ann.Type(lang); t != "marker_annotation" && t != "annotation" {
				continue
			}
			name := langast.FieldText(ann, "name", lang, src)
			if idx := strings.LastIndexByte(name, '.'); idx >= 0 {
				name = name[idx+1:]
			}
			if name != "" {
				out = append(out, javaAnnotationInfo{name: name, node: ann})
			}
		}
	}
	return out
}

func hasJavaAnnotation(anns []javaAnnotationInfo, names ...string) bool {
	for _, a := range anns {
		if stringInSlice(a.name, names) {
			return true
		}
	}
	return false
}

func extractJavaAnnotationStrings(anns []javaAnnotationInfo, targetAnns, attrKeys []string, lang *gotreesitter.Language, src []byte) []string {
	var out []string
	for _, a := range anns {
		if !stringInSlice(a.name, targetAnns) {
			continue
		}
		args := a.node.ChildByFieldName("arguments", lang)
		if args == nil {
			continue
		}
		for i := range args.NamedChildCount() {
			ch := args.NamedChild(i)
			if ch == nil {
				continue
			}
			if ch.Type(lang) == "element_value_pair" {
				if stringInSlice(langast.FieldText(ch, "key", lang, src), attrKeys) {
					out = append(out, collectJavaAnnValueItems(ch.ChildByFieldName("value", lang), lang, src)...)
				}
			} else if stringInSlice("value", attrKeys) {
				out = append(out, collectJavaAnnValueItems(ch, lang, src)...)
			}
		}
	}
	return out
}

func collectJavaAnnValueItems(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	if node == nil {
		return nil
	}
	if node.Type(lang) == "element_value_array_initializer" {
		var out []string
		for i := range node.NamedChildCount() {
			out = append(out, collectJavaAnnValueItems(node.NamedChild(i), lang, src)...)
		}
		return out
	}
	if s := javaExtractStringExpr(node, lang, src); s != "" {
		return []string{s}
	}
	if raw := strings.TrimSpace(node.Text(src)); raw != "" {
		return []string{raw}
	}
	return nil
}

func parseJavaImportNode(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) (javaImportDecl, bool) {
	var imp javaImportDecl
	for i := range node.ChildCount() {
		ch := node.Child(i)
		if ch == nil {
			continue
		}
		switch ch.Type(lang) {
		case "static":
			imp.isStatic = true
		case "asterisk":
			imp.isWildcard = true
		case "scoped_identifier", "identifier":
			imp.path = strings.TrimSpace(ch.Text(src))
		}
	}
	return imp, imp.path != ""
}

func javaImportsMatch(imports []javaImportDecl, needles ...string) bool {
	for _, imp := range imports {
		for _, n := range needles {
			if strings.Contains(imp.path, n) {
				return true
			}
		}
	}
	return false
}

func javaExtractStringExpr(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if node == nil {
		return ""
	}
	switch node.Type(lang) {
	case "string_literal":
		if s, ok := unquoteASTString(node.Text(src)); ok {
			return s
		}
	case "parenthesized_expression":
		if node.NamedChildCount() > 0 {
			return javaExtractStringExpr(node.NamedChild(0), lang, src)
		}
	case "binary_expression":
		if op := node.ChildByFieldName("operator", lang); op == nil || strings.TrimSpace(op.Text(src)) != "+" {
			return ""
		}
		left := javaExtractStringExpr(node.ChildByFieldName("left", lang), lang, src)
		right := javaExtractStringExpr(node.ChildByFieldName("right", lang), lang, src)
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

func joinJavaPaths(base, sub string) string {
	base, sub = strings.TrimSpace(base), strings.TrimSpace(sub)
	if base == "" {
		return sub
	}
	if sub == "" {
		return base
	}
	if strings.HasPrefix(sub, "http://") || strings.HasPrefix(sub, "https://") {
		return sub
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(sub, "/")
}

func normalizeJavaHTTPRoute(raw string) string {
	if r := normalizeRouteTemplate(raw); r != "" {
		return r
	}
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n\"'`;()") {
		return ""
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		s = u.Path
	}
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	s = routeDollarBraceRe.ReplaceAllString(s, "*")
	s = routeBraceRe.ReplaceAllString(s, "*")
	s = routeColonParamRe.ReplaceAllString(s, "/*")
	s = routeSprintfParamRe.ReplaceAllString(s, "/*")
	s = strings.TrimRight(s, "/")
	if strings.HasPrefix(s, "/") && len(s) > 1 {
		return s
	}
	return ""
}

func defaultNonEmpty(items []string) []string {
	if len(items) == 0 {
		return []string{""}
	}
	return items
}
