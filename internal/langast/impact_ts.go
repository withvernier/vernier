package langast

import (
	"os"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

type tsLinkKind uint8

const (
	tsModuleReference tsLinkKind = iota
	tsImportBinding
	tsNamedReexport
	tsStarReexport
)

type tsLink struct {
	file, provider, specifier string
	name, exported, local     string
	kind                      tsLinkKind
	namespace                 bool
}

type tsExportImpact struct {
	module, name, origin string
}

type tsModuleExports struct {
	local    map[string]bool
	explicit map[string]bool
}

func isImpactTS(lang Language) bool {
	return lang == LangTS || lang == LangTSX || lang == LangJS || lang == LangJSX
}

func resolveTSLinks(root string, files []parsedRepoFile, targets map[string]bool, links impactLinks) {
	hasTarget := false
	for _, f := range files {
		if targets[f.rel] && isImpactTS(f.outline.Language) {
			hasTarget = true
			break
		}
	}
	if !hasTarget {
		return
	}
	resolver := NewTSResolver(os.DirFS(root))
	reverse := make(map[string][]tsLink)
	exports := make(map[string]tsModuleExports)
	stars := make(map[string][]string)
	for _, f := range files {
		if !isImpactTS(f.outline.Language) {
			continue
		}
		edges, modExports := tsModuleLinks(f, resolver)
		exports[f.rel] = modExports
		for _, edge := range edges {
			if edge.kind == tsModuleReference {
				links.importContext(f.rel, edge.provider, edge.specifier, targets)
				continue
			}
			reverse[edge.provider] = append(reverse[edge.provider], edge)
			if edge.kind == tsStarReexport {
				stars[f.rel] = append(stars[f.rel], edge.provider)
			}
		}
	}
	queue := tsTargetExportSeeds(reverse, exports, stars, targets)
	propagateTSReexports(queue, reverse, exports, targets, links)
}

// Discover the named surface of targets that inherit exports through a star.
func tsTargetExportSeeds(reverse map[string][]tsLink, exports map[string]tsModuleExports, stars map[string][]string, targets map[string]bool) []tsExportImpact {
	needed := make(map[string]bool)
	var modules []string
	for target := range targets {
		needed[target] = true
		modules = append(modules, target)
	}
	for i := 0; i < len(modules); i++ {
		for _, provider := range stars[modules[i]] {
			if !needed[provider] {
				needed[provider] = true
				modules = append(modules, provider)
			}
		}
	}

	type namedExport struct{ module, name string }
	var pending []namedExport
	for _, module := range modules {
		for name := range exports[module].explicit {
			pending = append(pending, namedExport{module, name})
		}
	}
	var seeds []tsExportImpact
	seen := make(map[namedExport]bool)
	for i := 0; i < len(pending); i++ {
		current := pending[i]
		if seen[current] {
			continue
		}
		seen[current] = true
		if targets[current.module] {
			seeds = append(seeds, tsExportImpact{current.module, current.name, current.module})
		}
		for _, edge := range reverse[current.module] {
			if edge.kind == tsStarReexport && needed[edge.file] &&
				tsEdgeMatches(edge, current.name) && !exports[edge.file].explicit[current.name] {
				pending = append(pending, namedExport{edge.file, current.name})
			}
		}
	}
	return seeds
}

func propagateTSReexports(queue []tsExportImpact, reverse map[string][]tsLink, exports map[string]tsModuleExports, targets map[string]bool, links impactLinks) {
	seen := make(map[tsExportImpact]bool)
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		if seen[current] {
			continue
		}
		seen[current] = true
		for _, edge := range reverse[current.module] {
			if !tsEdgeMatches(edge, current.name) {
				continue
			}
			kind := "ts_import_binding"
			if edge.kind != tsImportBinding {
				kind = "ts_reexport"
				name, blocked := resolveTSReexport(edge, current.name, exports[edge.file])
				if blocked {
					continue
				}
				queue = append(queue, tsExportImpact{edge.file, name, current.origin})
			}
			if targets[edge.file] {
				continue
			}
			links.direct[edge.file] = append(links.direct[edge.file], ImpactEvidence{
				Path: edge.file, Kind: kind, RelatedPath: current.module, Symbol: current.name, Specifier: edge.specifier, OriginPath: current.origin,
			})
		}
	}
}

func tsEdgeMatches(edge tsLink, name string) bool {
	if edge.kind == tsStarReexport {
		return name != "default"
	}
	return edge.namespace || edge.name == name
}

func resolveTSReexport(edge tsLink, currentName string, mod tsModuleExports) (string, bool) {
	if edge.kind == tsStarReexport {
		return currentName, mod.explicit[currentName]
	}
	return edge.exported, mod.local[edge.exported]
}

func tsModuleLinks(f parsedRepoFile, resolver *TSResolver) ([]tsLink, tsModuleExports) {
	mod := tsModuleExports{local: make(map[string]bool), explicit: make(map[string]bool)}
	tree, lang, err := parseTolerant(f.outline.Language, f.src)
	if err != nil {
		return nil, mod
	}
	defer tree.Release()
	imports := make(map[string]tsLink)
	var out, localExports []tsLink
	eachChild(tree.RootNode(), func(node *gotreesitter.Node) {
		kind := node.Type(lang)
		if kind != "import_statement" && kind != "export_statement" {
			return
		}
		source := node.ChildByFieldName("source", lang)
		spec, _ := unquoteJSString(source, lang, f.src)
		edge := tsLink{file: f.rel, provider: resolver.Resolve(f.rel, spec).File, specifier: spec}
		if edge.provider != "" {
			out = append(out, edge)
		}
		bindings := appendTSBindings(nil, node, lang, f.src, edge)
		if kind == "import_statement" {
			for _, b := range bindings {
				imports[b.local] = b
			}
		} else if source == nil {
			recordTSLocalDeclarations(node, lang, f.src, mod)
			localExports = append(localExports, bindings...)
			return
		} else {
			for _, b := range bindings {
				if b.kind == tsNamedReexport {
					mod.explicit[b.exported] = true
				}
			}
		}
		if edge.provider != "" {
			out = append(out, bindings...)
		}
	})
	for _, b := range localExports {
		mod.explicit[b.exported] = true
		if imported, ok := imports[b.name]; ok {
			if imported.provider != "" {
				imported.kind, imported.exported = tsNamedReexport, b.exported
				out = append(out, imported)
			}
		} else {
			mod.local[b.exported] = true
		}
	}
	return out, mod
}

func recordTSLocalDeclarations(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, mod tsModuleExports) {
	for i := range node.ChildCount() {
		if node.Child(i).Type(lang) == "default" {
			mod.local["default"], mod.explicit["default"] = true, true
			return
		}
	}
	var symbols []SymbolOutline
	collectTSDecl(node, lang, src, true, nil, &symbols)
	for _, sym := range symbols {
		mod.local[sym.Name], mod.explicit[sym.Name] = true, true
	}
}

func appendTSBindings(out []tsLink, node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, base tsLink) []tsLink {
	for i := range node.ChildCount() {
		child := node.Child(i)
		edge := base
		switch child.Type(lang) {
		case "*":
			if node.Type(lang) == "export_statement" {
				edge.kind = tsStarReexport
				out = append(out, edge)
			}
		case "namespace_export":
			edge.kind, edge.namespace = tsNamedReexport, true
			eachChild(child, func(alias *gotreesitter.Node) {
				switch alias.Type(lang) {
				case "identifier", "string":
					edge.exported = tsBindingName(alias, lang, src)
					out = append(out, edge)
				}
			})
		case "namespace_import":
			edge.kind, edge.namespace = tsImportBinding, true
			edge.local = firstChildTextByTypes(child, lang, src, "identifier")
			if edge.local != "" {
				out = append(out, edge)
			}
		case "import_clause", "named_imports", "export_clause":
			out = appendTSBindings(out, child, lang, src, edge)
		case "identifier":
			if node.Type(lang) == "import_clause" {
				edge.kind, edge.name, edge.local = tsImportBinding, "default", child.Text(src)
				out = append(out, edge)
			}
		case "import_specifier", "export_specifier":
			if binding, ok := tsSpecifierBinding(child, lang, src, edge); ok {
				out = append(out, binding)
			}
		}
	}
	return out
}

func tsSpecifierBinding(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, edge tsLink) (tsLink, bool) {
	name := node.ChildByFieldName("name", lang)
	if name == nil {
		return tsLink{}, false
	}
	edge.name = tsBindingName(name, lang, src)
	alias := edge.name
	if n := node.ChildByFieldName("alias", lang); n != nil {
		alias = tsBindingName(n, lang, src)
	}
	if node.Type(lang) == "export_specifier" {
		edge.kind, edge.exported = tsNamedReexport, alias
	} else {
		edge.kind, edge.local = tsImportBinding, alias
	}
	return edge, true
}

func tsBindingName(node *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	if name, ok := unquoteJSString(node, lang, src); ok {
		return name
	}
	return node.Text(src)
}
