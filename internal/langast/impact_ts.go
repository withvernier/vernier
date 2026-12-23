package langast

import (
	"maps"
	"os"
	"strings"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

type tsLink struct {
	file, provider, specifier string
	name, exported            string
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
	modules := make(map[string]parsedRepoFile)
	for _, f := range files {
		if isImpactTS(f.outline.Language) {
			modules[f.rel] = f
		}
	}
	if !hasTSTarget(modules, targets) {
		return
	}
	resolver := NewTSResolver(os.DirFS(root))
	reverse := make(map[string][]tsLink)
	exports := make(map[string]tsModuleExports)
	var queue []tsExportImpact
	for _, f := range files {
		if !isImpactTS(f.outline.Language) {
			continue
		}
		edges, modExports := tsModuleLinks(f, resolver)
		exports[f.rel] = modExports
		if targets[f.rel] {
			for name := range modExports.explicit {
				queue = append(queue, tsExportImpact{f.rel, name, f.rel})
			}
		}
		for _, edge := range edges {
			links.importContext(f.rel, edge.provider, edge.specifier, targets)
			reverse[edge.provider] = append(reverse[edge.provider], edge)
		}
	}
	propagateTSReexports(queue, reverse, exports, targets, links)
}

func hasTSTarget(modules map[string]parsedRepoFile, targets map[string]bool) bool {
	for target := range targets {
		if _, ok := modules[target]; ok {
			return true
		}
	}
	return false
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
			if edge.exported != "" {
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
	if edge.name == name {
		return true
	}
	return edge.name == "*" && (edge.exported != "*" || name != "default")
}

func resolveTSReexport(edge tsLink, currentName string, mod tsModuleExports) (string, bool) {
	if edge.exported == "*" {
		return currentName, mod.local[currentName] || mod.explicit[currentName]
	}
	return edge.exported, mod.local[edge.exported]
}

func tsModuleLinks(f parsedRepoFile, resolver *TSResolver) ([]tsLink, tsModuleExports) {
	local := namesInFile(f, true)
	mod := tsModuleExports{local: local, explicit: maps.Clone(local)}
	tree, lang, err := parseTolerant(f.outline.Language, f.src)
	if err != nil {
		return nil, mod
	}
	defer tree.Release()
	var out []tsLink
	eachChild(tree.RootNode(), func(node *gotreesitter.Node) {
		kind := node.Type(lang)
		if kind != "import_statement" && kind != "export_statement" {
			return
		}
		spec := strings.Trim(fieldText(node, "source", lang, f.src), `"'`)
		provider := ""
		if spec != "" {
			provider = resolver.Resolve(f.rel, spec).File
		}
		edge := tsLink{file: f.rel, provider: provider, specifier: spec}
		bindings := appendTSBindings(nil, node, lang, f.src, edge)
		if kind == "export_statement" {
			recordTSExportNames(node, lang, spec, bindings, mod)
		}
		if provider == "" {
			return
		}
		out = append(out, edge)
		out = append(out, bindings...)
	})
	return out, mod
}

func recordTSExportNames(node *gotreesitter.Node, lang *gotreesitter.Language, spec string, bindings []tsLink, mod tsModuleExports) {
	if spec == "" {
		for i := range node.ChildCount() {
			if node.Child(i).Type(lang) == "default" {
				mod.local["default"] = true
				mod.explicit["default"] = true
			}
		}
	}
	for _, b := range bindings {
		if b.exported == "" || b.exported == "*" {
			continue
		}
		mod.explicit[b.exported] = true
		if spec == "" {
			mod.local[b.exported] = true
		}
	}
}

func appendTSBindings(out []tsLink, node *gotreesitter.Node, lang *gotreesitter.Language, src []byte, edge tsLink) []tsLink {
	for i := range node.ChildCount() {
		child := node.Child(i)
		switch child.Type(lang) {
		case "*":
			if node.Type(lang) == "export_statement" {
				edge.name, edge.exported = "*", "*"
				out = append(out, edge)
			}
		case "namespace_export":
			if node.Type(lang) == "export_statement" {
				if alias := firstChildTextByTypes(child, lang, src, "identifier", "string"); alias != "" {
					edge.name, edge.exported = "*", strings.Trim(alias, `"'`)
					out = append(out, edge)
				}
			}
		case "import_clause", "named_imports", "export_clause":
			out = appendTSBindings(out, child, lang, src, edge)
		case "identifier":
			if node.Type(lang) == "import_clause" {
				edge.name = "default"
				out = append(out, edge)
			}
		case "import_specifier", "export_specifier":
			edge.name = fieldText(child, "name", lang, src)
			if child.Type(lang) == "export_specifier" {
				edge.exported = fieldText(child, "alias", lang, src)
				if edge.exported == "" {
					edge.exported = edge.name
				}
			}
			if edge.name != "" {
				out = append(out, edge)
			}
		}
	}
	return out
}
