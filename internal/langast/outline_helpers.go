package langast

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func eachChild(n *gotreesitter.Node, fn func(*gotreesitter.Node)) {
	if n == nil {
		return
	}
	for i := range n.NamedChildCount() {
		if ch := n.NamedChild(i); ch != nil {
			fn(ch)
		}
	}
}

func newNodeSym(n *gotreesitter.Node, src []byte, name, qual, kind string, exported bool, anns []string) SymbolOutline {
	return SymbolOutline{Name: name, Qualified: qual, Kind: kind, Exported: exported, Signature: compactNodeHeader(n, src), Annotations: anns, StartLine: int(n.StartPoint().Row) + 1, EndLine: int(n.EndPoint().Row) + 1}
}

func collectNestedFuncs(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix, funcType string, nameTypes []string, out *[]SymbolOutline) {
	eachChild(node, func(ch *gotreesitter.Node) {
		if ch.Type(lang) == funcType {
			if name := cmp.Or(fieldText(ch, "name", lang, src), firstChildTextByTypes(ch, lang, src, nameTypes...)); name != "" {
				hdr := compactNodeHeader(ch, src)
				*out = append(*out, newNodeSym(ch, src, name, qualifyPrefix(prefix, name), "method", !strings.HasPrefix(name, "_") && !strings.Contains(hdr, "private "), nil))
			}
			return
		}
		collectNestedFuncs(ch, lang, src, prefix, funcType, nameTypes, out)
	})
}

func compactNodeHeader(node *gotreesitter.Node, src []byte) string {
	text := node.Text(src)
	if bIdx := strings.IndexByte(text, '{'); bIdx >= 0 {
		text = text[:bIdx]
	} else if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		text = text[:nl]
	}
	var kept []string
	for _, ln := range strings.Split(text, "\n") {
		if tr := strings.TrimSpace(ln); tr != "" && !strings.HasPrefix(tr, "@") && !strings.HasPrefix(tr, "#[") {
			kept = append(kept, tr)
		}
	}
	return compactOneLine(strings.Join(kept, " "), 120)
}

func compactOneLine(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if maxLen > 3 && len(s) > maxLen {
		cut := maxLen - 3
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut] + "..."
	}
	return s
}

func collectDistinctAnnotations(syms []SymbolOutline) []string {
	var out []string
	var walk func([]SymbolOutline)
	walk = func(list []SymbolOutline) {
		for _, s := range list {
			for _, a := range s.Annotations {
				short, _, _ := strings.Cut(a, "(")
				out = append(out, short)
			}
			walk(s.Children)
		}
	}
	walk(syms)
	return dedupeSortedStrings(out)
}

func dedupeSortedStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	cp := slices.Clone(in)
	slices.Sort(cp)
	return slices.Compact(cp)
}

func lineSnippet(src []byte, line int) string {
	lines := bytes.Split(src, []byte{'\n'})
	if line < 1 || line > len(lines) {
		return ""
	}
	return compactOneLine(string(lines[line-1]), 140)
}

func sortedKeys[K ~string | ~int, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Collect separate exports before walking declarations. Aliases refer to the
// local name, whereas re-exports with a source never refer to a local binding.
func tsLocalExports(root *gotreesitter.Node, lang *gotreesitter.Language, src []byte) map[string]bool {
	names := make(map[string]bool)
	eachChild(root, func(stmt *gotreesitter.Node) {
		if stmt.Type(lang) != "export_statement" || stmt.ChildByFieldName("source", lang) != nil {
			return
		}
		if value := stmt.ChildByFieldName("value", lang); value != nil && value.Type(lang) == "identifier" {
			names[value.Text(src)] = true
		}
		eachChild(stmt, func(clause *gotreesitter.Node) {
			if clause.Type(lang) != "export_clause" {
				return
			}
			eachChild(clause, func(spec *gotreesitter.Node) {
				if spec.Type(lang) == "export_specifier" {
					names[fieldText(spec, "name", lang, src)] = true
				}
			})
		})
	})
	return names
}

// A parameter pattern or inline type can contain braces before the body.
func tsFunctionHeader(decl, fn *gotreesitter.Node, lang *gotreesitter.Language, src []byte, prefix string) string {
	end := fn.EndByte()
	if body := fn.ChildByFieldName("body", lang); body != nil {
		end = body.StartByte()
	}
	return compactOneLine(prefix+string(src[decl.StartByte():end]), 120)
}

func collectTSVariables(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, exported bool, exports map[string]bool, out *[]SymbolOutline) {
	keyword := cmp.Or(fieldText(node, "kind", lang, src), "var")
	eachChild(node, func(vd *gotreesitter.Node) {
		if vd.Type(lang) != "variable_declarator" {
			return
		}
		pattern := vd.ChildByFieldName("name", lang)
		fn := tsFunctionValue(vd, lang)
		eachTSBinding(pattern, lang, func(id *gotreesitter.Node) {
			name := id.Text(src)
			sym := SymbolOutline{
				Name: name, Qualified: name, Kind: keyword, Exported: exported || exports[name],
				StartLine: int(id.StartPoint().Row) + 1, EndLine: int(vd.EndPoint().Row) + 1,
			}
			switch {
			case pattern.Type(lang) != "identifier":
				sym.Signature = compactOneLine(keyword+" "+name, 120)
			case fn != nil:
				sym.Kind = "func"
				sym.Signature = tsFunctionHeader(vd, fn, lang, src, keyword+" ")
			default:
				sym.Signature = compactOneLine(keyword+" "+compactNodeHeader(vd, src), 120)
			}
			*out = append(*out, sym)
		})
	})
}
